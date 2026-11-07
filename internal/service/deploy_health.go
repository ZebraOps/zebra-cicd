package service

import (
	"context"
	"fmt"
	"os"
	"strconv"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"
)

// deploymentTarget 是一份 YAML 里需要等就绪的 Deployment
type deploymentTarget struct {
	Namespace string
	Name      string
}

// rolloutTimeout 部署就绪等待时长，默认 180 秒。
// 太短会把正常滚动更新判成失败，太长会让任务卡住；3 分钟是「镜像能拉、启动不慢」的经验值。
func rolloutTimeout() time.Duration {
	if v := os.Getenv("ZEBRA_DEPLOY_ROLLOUT_TIMEOUT_SECONDS"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 {
			return time.Duration(n) * time.Second
		}
	}
	return 180 * time.Second
}

// 这些容器等待原因意味着「不会自己好」，没必要等满超时
var fatalWaitingReasons = map[string]string{
	"ImagePullBackOff":           "镜像拉不下来",
	"ErrImagePull":               "镜像拉取失败",
	"InvalidImageName":           "镜像名不合法",
	"CrashLoopBackOff":           "容器反复重启",
	"CreateContainerConfigError": "容器配置错误（缺 ConfigMap/Secret？）",
	"CreateContainerError":       "容器创建失败",
}

// waitForRollout 等 Deployment 真正就绪才算部署成功。
//
// 之前 apply 成功就返回 SUCCESS —— Deployment 对象建出来了，但 Pod 可能在
// ImagePullBackOff，页面上却是绿色的「部署成功完成」，等于骗人。
func (s *DeployService) waitForRollout(ctx context.Context, clientset kubernetes.Interface, ns, name string, timeout time.Duration) (string, error) {
	deadline := time.Now().Add(timeout)
	var last string

	for {
		dep, err := clientset.AppsV1().Deployments(ns).Get(ctx, name, metav1.GetOptions{})
		if err != nil {
			return "", fmt.Errorf("读取 Deployment %s/%s 失败: %v", ns, name, err)
		}

		desired := int32(1)
		if dep.Spec.Replicas != nil {
			desired = *dep.Spec.Replicas
		}

		last = fmt.Sprintf("期望 %d 副本，已更新 %d、可用 %d、不可用 %d",
			desired, dep.Status.UpdatedReplicas, dep.Status.AvailableReplicas, dep.Status.UnavailableReplicas)

		// 就绪：新版本滚动完成且全部可用
		if dep.Status.ObservedGeneration >= dep.Generation &&
			dep.Status.UpdatedReplicas >= desired &&
			dep.Status.AvailableReplicas >= desired &&
			dep.Status.UnavailableReplicas == 0 {
			return fmt.Sprintf("%s/%s 已就绪（%d/%d Pod）", ns, name, dep.Status.AvailableReplicas, desired), nil
		}

		// 快速失败：Pod 卡在拉镜像/崩溃循环，等满超时只是浪费 3 分钟
		if reason, podName, found := s.fatalPodState(ctx, clientset, dep); found {
			detail := fatalWaitingReasons[reason]
			if detail == "" {
				detail = "容器无法启动"
			}
			return "", fmt.Errorf("%s：Pod %s（%s）", detail, podName, reason)
		}

		if time.Now().After(deadline) {
			return "", fmt.Errorf("等待 Pod 就绪超时（%s）：%s", timeout, last)
		}
		select {
		case <-ctx.Done():
			return "", fmt.Errorf("部署被取消: %v", ctx.Err())
		case <-time.After(5 * time.Second):
		}
	}
}

// fatalPodState 找该 Deployment 下有没有「不会自己好」的容器状态。
// 只看等待原因：Pod 还在 ContainerCreating、Pending 都属于正常过程。
func (s *DeployService) fatalPodState(ctx context.Context, clientset kubernetes.Interface, dep *appsv1.Deployment) (reason, podName string, found bool) {
	selector, err := metav1.LabelSelectorAsSelector(dep.Spec.Selector)
	if err != nil || selector.Empty() {
		return "", "", false
	}

	pods, err := clientset.CoreV1().Pods(dep.Namespace).List(ctx, metav1.ListOptions{
		LabelSelector: selector.String(),
	})
	if err != nil {
		return "", "", false
	}

	for _, pod := range pods.Items {
		for _, cs := range pod.Status.ContainerStatuses {
			if cs.State.Waiting == nil {
				continue
			}
			r := cs.State.Waiting.Reason
			if _, ok := fatalWaitingReasons[r]; ok {
				return r, pod.Name, true
			}
		}
	}
	return "", "", false
}
