package service

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	apiequality "k8s.io/apimachinery/pkg/api/equality"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"
	kubescheme "k8s.io/client-go/kubernetes/scheme"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/tools/remotecommand"
	utilexec "k8s.io/utils/exec"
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
func (s *DeployService) waitForRollout(ctx context.Context, clientset kubernetes.Interface, ns, name string, timeout time.Duration, progress func(string), cancelCheck func() bool) (string, error) {
	deadline := time.Now().Add(timeout)
	var last string

	for {
		if cancelCheck != nil && cancelCheck() {
			return "", errCancelled
		}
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

		if progress != nil {
			progress(fmt.Sprintf("%s/%s 等待就绪：%s（已等 %ds）", ns, name, last,
				int(time.Since(deadline.Add(-timeout)).Seconds())))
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

// currentPodTemplateHash 找到「与 Deployment 当前模板一致」的 ReplicaSet 的 pod-template-hash。
//
// 为什么需要：Deployment 名下会残留多个历史 ReplicaSet，它们的 Pod 可能卡在
// ImagePullBackOff（比如上一版镜像名写错）。只看 selector 会把那些"早就该被替换"的
// 旧 Pod 也当成新版本的 Pod，于是新版本明明起来了，发布还被判失败。
func currentPodTemplateHash(ctx context.Context, clientset kubernetes.Interface, dep *appsv1.Deployment) string {
	rss, err := clientset.AppsV1().ReplicaSets(dep.Namespace).List(ctx, metav1.ListOptions{})
	if err != nil {
		return ""
	}
	for _, rs := range rss.Items {
		if !metav1.IsControlledBy(&rs, dep) {
			continue
		}
		if !apiequality.Semantic.DeepEqual(rs.Spec.Template, dep.Spec.Template) {
			continue
		}
		return rs.Labels["pod-template-hash"]
	}
	return ""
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

	hash := currentPodTemplateHash(ctx, clientset, dep)

	for _, pod := range pods.Items {
		// 只认当前模板那批 Pod；旧 ReplicaSet 的残留 Pod 不参与判定
		if hash != "" && pod.Labels["pod-template-hash"] != hash {
			continue
		}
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

// 健康检查默认等待时长：Pod Ready 之后应用还要几秒才真正对外服务
const healthCheckTimeout = 30 * time.Second

// checkApplicationHealth Pod 就绪后再探一次应用的 HTTP 健康检查。
//
// 为什么需要：K8s 的 readiness 只说明容器活着；应用可能 500、依赖没连上。
// 走 API Server 的 Pod proxy 发请求，不要求控制面能直连 Pod IP
// （kind 里 Pod 在 Docker 网络中，CICD 容器根本路由不过去）。
func (s *DeployService) checkApplicationHealth(ctx context.Context, clientset kubernetes.Interface, restCfg *rest.Config, ns string, dep *appsv1.Deployment, spec healthCheckSpec, fallbackPort int) (string, error) {
	// exec 探针：在容器里执行一条命令，退出码 0 才算健康。
	// 场景：只暴露 gRPC / 只监听内网端口 / 需要一个只读 DB 连通性检查的服务，
	// HTTP 探针根本表达不了。
	if spec.Type == "exec" {
		if strings.TrimSpace(spec.URL) == "" {
			return "", nil // 没配命令就跳过，不假装检查过
		}
		return s.runExecProbe(ctx, clientset, restCfg, ns, dep, spec)
	}
	if spec.URL == "" || (spec.Type != "" && spec.Type != "http") {
		return "", nil // 没配就跳过，不假装检查过
	}

	matcher, expr, err := parseExpectedStatus(spec.ExpectedStatus)
	if err != nil {
		return "", fmt.Errorf("健康检查配置有误: %v", err)
	}
	headers := parseHealthHeaders(spec.Headers)

	path := spec.URL
	if !strings.HasPrefix(path, "/") {
		path = "/" + path
	}

	port := fallbackPort
	if port <= 0 {
		port = 80
	}
	// 优先用容器声明的端口（Service 端口可能和容器端口不同）
	if len(dep.Spec.Template.Spec.Containers) > 0 && len(dep.Spec.Template.Spec.Containers[0].Ports) > 0 {
		port = int(dep.Spec.Template.Spec.Containers[0].Ports[0].ContainerPort)
	}

	selector, err := metav1.LabelSelectorAsSelector(dep.Spec.Selector)
	if err != nil || selector.Empty() {
		return "", fmt.Errorf("拿不到 Deployment 选择器，无法定位 Pod 做健康检查")
	}

	deadline := time.Now().Add(healthCheckTimeout)
	var lastErr string

	for {
		pods, err := clientset.CoreV1().Pods(ns).List(ctx, metav1.ListOptions{LabelSelector: selector.String()})
		if err == nil {
			hash := currentPodTemplateHash(ctx, clientset, dep)
			readyPods := make([]string, 0, len(pods.Items))
			for _, pod := range pods.Items {
				if hash != "" && pod.Labels["pod-template-hash"] != hash {
					continue // 旧版本 Pod 不参与健康检查
				}
				if podReady(pod) {
					readyPods = append(readyPods, pod.Name)
				}
			}

			// allPods=false（默认）：探一个通过就算过，快
			// allPods=true：所有 Ready Pod 都要通过，慢但能发现"个别副本是坏的"
			passed := 0
			failed := ""
			for _, podName := range readyPods {
				code, body, err := proxyHTTP(ctx, clientset, ns, podName, port, path, headers)
				if err != nil {
					failed = fmt.Sprintf("%s: %v", podName, err)
					break
				}
				if !matcher(code) {
					failed = fmt.Sprintf("%s: GET %s 返回 %d，不在期望状态码 %s 内", podName, path, code, expr)
					break
				}
				if spec.BodyContains != "" && !strings.Contains(body, spec.BodyContains) {
					preview := body
					if len(preview) > 120 {
						preview = preview[:120] + "…"
					}
					failed = fmt.Sprintf("%s: 响应体不含 %q（实际: %s）", podName, spec.BodyContains, preview)
					break
				}
				passed++
				if !spec.AllPods {
					return healthPassMessage(podName, path, code, expr, spec.BodyContains, 0, 0), nil
				}
			}

			if spec.AllPods && len(readyPods) > 0 {
				if failed == "" && passed == len(readyPods) {
					return fmt.Sprintf("健康检查通过（%d/%d Pod，GET %s 返回 %d，期望 %s）", passed, len(readyPods), path, 200, expr), nil
				}
				lastErr = failed
			} else if failed != "" {
				lastErr = failed
			}
		}

		if time.Now().After(deadline) {
			if lastErr == "" {
				lastErr = "没有可用的 Pod"
			}
			return "", fmt.Errorf("健康检查失败（%s 内未通过）：%s", healthCheckTimeout, lastErr)
		}
		select {
		case <-ctx.Done():
			return "", fmt.Errorf("健康检查被取消: %v", ctx.Err())
		case <-time.After(3 * time.Second):
		}
	}
}

// podReady 判断 Pod 的 Ready condition
func podReady(pod corev1.Pod) bool {
	if pod.DeletionTimestamp != nil {
		return false
	}
	for _, c := range pod.Status.Conditions {
		if c.Type == corev1.PodReady {
			return c.Status == corev1.ConditionTrue
		}
	}
	return false
}

// proxyGet 通过 API Server 的 Pod proxy 发 HTTP GET，返回状态码
func proxyGet(ctx context.Context, clientset kubernetes.Interface, ns, pod string, port int, path string) (int, error) {
	res := clientset.CoreV1().Pods(ns).ProxyGet("http", pod, strconv.Itoa(port), path, nil)
	raw, err := res.DoRaw(ctx)
	if err != nil {
		return 0, err
	}
	_ = raw
	return 200, nil // DoRaw 只有 2xx 才不报错，非 2xx 会带 StatusError
}

// healthPassMessage 拼一句"通过了什么"，把判定条件写出来，
// 否则用户不知道"通过"是按哪个标准判的。
func healthPassMessage(pod, path string, code int, expr, bodyContains string, passed, total int) string {
	base := fmt.Sprintf("健康检查通过（GET %s 返回 %d，期望 %s）", path, code, expr)
	if bodyContains != "" {
		base += fmt.Sprintf("，响应体包含 %q", bodyContains)
	}
	if total > 0 {
		base = fmt.Sprintf("健康检查通过（%d/%d Pod，GET %s 返回 %d，期望 %s）", passed, total, path, code, expr)
	}
	return base
}

// runExecProbe 在 Pod 里执行健康检查命令（type=exec 时 URL 字段存命令）。
//
// 为什么用 exec 而不是自己建 TCP 连接：kind 里 Pod 在 Docker 网络，CICD 容器
// 路由不过去；而 exec 走 API Server 的 SPDY，不需要任何网络可达性。
func (s *DeployService) runExecProbe(ctx context.Context, clientset kubernetes.Interface, restCfg *rest.Config, ns string, dep *appsv1.Deployment, spec healthCheckSpec) (string, error) {
	command := strings.TrimSpace(spec.URL)
	if restCfg == nil {
		return "", fmt.Errorf("exec 健康检查需要集群 rest 配置（读不到集群凭据）")
	}

	selector, err := metav1.LabelSelectorAsSelector(dep.Spec.Selector)
	if err != nil || selector.Empty() {
		return "", fmt.Errorf("拿不到 Deployment 选择器，无法定位 Pod 做健康检查")
	}

	deadline := time.Now().Add(healthCheckTimeout)
	var lastErr string
	for {
		pods, listErr := clientset.CoreV1().Pods(ns).List(ctx, metav1.ListOptions{LabelSelector: selector.String()})
		if listErr == nil {
			hash := currentPodTemplateHash(ctx, clientset, dep)
			for _, pod := range pods.Items {
				if hash != "" && pod.Labels["pod-template-hash"] != hash {
					continue
				}
				if !podReady(pod) {
					continue
				}
				container := ""
				if len(pod.Spec.Containers) > 0 {
					container = pod.Spec.Containers[0].Name
				}
				out, code, execErr := execInPod(ctx, restCfg, ns, pod.Name, container, command)
				if execErr == nil && code == 0 {
					return fmt.Sprintf("健康检查通过（exec %q 退出码 0%s）", command, shortOut(out)), nil
				}
				if execErr != nil {
					lastErr = fmt.Sprintf("%s: %v", pod.Name, execErr)
				} else {
					lastErr = fmt.Sprintf("%s: 命令退出码 %d%s", pod.Name, code, shortOut(out))
				}
				break // 只探第一个就绪 Pod 即可（与 HTTP 探针的 allPods=false 一致）
			}
		}
		if time.Now().After(deadline) {
			if lastErr == "" {
				lastErr = "没有可用的 Pod"
			}
			return "", fmt.Errorf("健康检查失败（%s 内未通过）：%s", healthCheckTimeout, lastErr)
		}
		select {
		case <-ctx.Done():
			return "", fmt.Errorf("健康检查被取消: %v", ctx.Err())
		case <-time.After(3 * time.Second):
		}
	}
}

// execInPod 在容器里执行一条 shell 命令，返回合并输出与退出码。
//
// 走 SPDY exec（与网页终端同一条链路），因此不依赖控制面到 Pod 的网络可达性；
// 超时用 context 控制，避免一条挂死的命令把整次发布卡住。
func execInPod(ctx context.Context, restCfg *rest.Config, ns, pod, container, command string) (string, int, error) {
	execCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()

	clientset, err := kubernetes.NewForConfig(restCfg)
	if err != nil {
		return "", -1, fmt.Errorf("构造 exec 客户端失败: %w", err)
	}

	options := &corev1.PodExecOptions{
		Container: container,
		Command:   []string{"/bin/sh", "-c", command},
		Stdout:    true,
		Stderr:    true,
	}
	u := clientset.CoreV1().RESTClient().Post().
		Resource("pods").
		Name(pod).
		Namespace(ns).
		SubResource("exec").
		VersionedParams(options, kubescheme.ParameterCodec).URL()

	executor, err := remotecommand.NewSPDYExecutor(restCfg, "POST", u)
	if err != nil {
		return "", -1, fmt.Errorf("建立 exec 通道失败: %w", err)
	}

	var buf bytes.Buffer
	err = executor.StreamWithContext(execCtx, remotecommand.StreamOptions{
		Stdout: &buf, Stderr: &buf, Tty: false,
	})
	if err != nil {
		var ee utilexec.ExitError
		if errors.As(err, &ee) {
			return buf.String(), ee.ExitStatus(), nil
		}
		return buf.String(), -1, err
	}
	return buf.String(), 0, nil
}

// shortOut 把命令输出压成一句话（最多 80 字），失败时要让人看见原因
func shortOut(out string) string {
	out = strings.TrimSpace(strings.ReplaceAll(out, "\n", " "))
	if out == "" {
		return ""
	}
	if len(out) > 80 {
		out = out[:80] + "…"
	}
	return "，输出: " + out
}
