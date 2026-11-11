package service

import (
	"context"
	"fmt"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// PodDeleteResult 删除 Pod 的结果
type PodDeleteResult struct {
	Name         string `json:"name"`
	Namespace    string `json:"namespace"`
	Owner        string `json:"owner"`         // 控制器，空表示裸 Pod
	WillRecreate bool   `json:"will_recreate"` // 有控制器 → 会被重建
	Message      string `json:"message"`
}

// DeletePodChecked 删除 Pod 并告诉调用方「删完会不会被重建」。
//
// 语义差别很大：Deployment 管理的 Pod 删掉会被立刻重建（等于重启一个副本），
// 裸 Pod 删掉就真的没了。不区分的话用户会误以为自己在缩容。
func (s *K8SService) DeletePodChecked(clusterID uint, namespace, name string) (*PodDeleteResult, error) {
	cs, err := s.clientset(clusterID)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	pod, err := cs.CoreV1().Pods(namespace).Get(ctx, name, metav1.GetOptions{})
	if err != nil {
		return nil, fmt.Errorf("获取 Pod %s 失败: %w", name, err)
	}

	res := &PodDeleteResult{Name: name, Namespace: namespace}
	if len(pod.OwnerReferences) > 0 {
		ref := pod.OwnerReferences[0]
		res.Owner = ref.Kind + "/" + ref.Name
		res.WillRecreate = true
	}

	if err := cs.CoreV1().Pods(namespace).Delete(ctx, name, metav1.DeleteOptions{}); err != nil {
		return nil, fmt.Errorf("删除 Pod 失败: %w", err)
	}

	if res.WillRecreate {
		res.Message = fmt.Sprintf("已删除 %s，%s 会自动创建一个新的 Pod", name, res.Owner)
	} else {
		res.Message = fmt.Sprintf("已删除 %s（裸 Pod，不会被重建）", name)
	}
	return res, nil
}
