package service

import (
	"bytes"
	"context"
	"fmt"
	"github.com/ZebraOps/zebra-cicd/internal/core"
	"strings"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/kubernetes/scheme"
	"k8s.io/client-go/tools/remotecommand"
)

// P2/P4：容器内执行命令、工作负载重启
//
// 说明：这里是**非交互式 exec**（一次一条命令，拿回 stdout+stderr），
// 不是 TTY 终端。理由：TTY 要 WebSocket + xterm，攻击面大得多，
// 而排查场景里 90% 的操作是「看一眼进程/配置/网络」，一条条跑就够。

// ExecResult 命令结果
type ExecResult struct {
	Output   string `json:"output"`
	ExitCode int    `json:"exit_code"`
	Command  string `json:"command"`
	Duration string `json:"duration"`
}

// ExecPod 在容器里跑一条命令（默认 /bin/sh -c）
func (s *K8SService) ExecPod(clusterID uint, namespace, pod, container, command string) (*ExecResult, error) {
	if strings.TrimSpace(command) == "" {
		return nil, fmt.Errorf("命令不能为空")
	}
	// 最基本的防线：拒绝明显破坏性的命令（真正的护栏在权限与审计，这里只挡误操作）
	lower := strings.ToLower(command)
	for _, bad := range []string{"rm -rf /", "mkfs", "shutdown", "reboot", ":(){", "> /dev/sda"} {
		if strings.Contains(lower, bad) {
			return nil, fmt.Errorf("命令被拒绝（危险操作）：%s", bad)
		}
	}

	cluster, err := s.clusterRepo.GetByID(clusterID)
	if err != nil {
		return nil, err
	}
	clientset, err := s.createK8sClient(cluster)
	if err != nil {
		return nil, err
	}
	cfg, err := core.NewRestConfigFromClusterConfig(cluster.ApiServer, cluster.CaCert,
		cluster.ClientCert, cluster.ClientKey, cluster.Token, cluster.SkipVerify)
	if err != nil {
		return nil, err
	}

	req := clientset.CoreV1().RESTClient().Post().
		Resource("pods").Name(pod).Namespace(namespace).SubResource("exec").
		VersionedParams(&corev1.PodExecOptions{
			Container: container,
			Command:   []string{"/bin/sh", "-c", command},
			Stdout:    true,
			Stderr:    true,
		}, scheme.ParameterCodec)

	exec, err := remotecommand.NewSPDYExecutor(cfg, "POST", req.URL())
	if err != nil {
		return nil, err
	}

	start := time.Now()
	var stdout, stderr bytes.Buffer
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	execErr := exec.StreamWithContext(ctx, remotecommand.StreamOptions{Stdout: &stdout, Stderr: &stderr})

	out := stdout.String()
	if stderr.Len() > 0 {
		if out != "" && !strings.HasSuffix(out, "\n") {
			out += "\n"
		}
		out += stderr.String()
	}
	res := &ExecResult{
		Output:   out,
		Command:  command,
		Duration: time.Since(start).Round(time.Millisecond).String(),
	}
	if execErr != nil {
		res.ExitCode = 1
		if res.Output == "" {
			res.Output = execErr.Error()
		}
	}
	return res, nil
}

// RestartWorkload 滚动重启 Deployment / StatefulSet / DaemonSet
func (s *K8SService) RestartWorkload(clusterID uint, namespace, kind, name string) (string, error) {
	cluster, err := s.clusterRepo.GetByID(clusterID)
	if err != nil {
		return "", err
	}
	clientset, err := s.createK8sClient(cluster)
	if err != nil {
		return "", err
	}
	ctx := context.Background()
	now := time.Now().Format(time.RFC3339)
	patch := fmt.Sprintf(`{"spec":{"template":{"metadata":{"annotations":{"kubectl.kubernetes.io/restartedAt":"%s"}}}}}`, now)

	switch kind {
	case "Deployment", "":
		_, err = clientset.AppsV1().Deployments(namespace).Patch(ctx, name, types.StrategicMergePatchType, []byte(patch), metav1.PatchOptions{})
	case "StatefulSet":
		_, err = clientset.AppsV1().StatefulSets(namespace).Patch(ctx, name, types.StrategicMergePatchType, []byte(patch), metav1.PatchOptions{})
	case "DaemonSet":
		_, err = clientset.AppsV1().DaemonSets(namespace).Patch(ctx, name, types.StrategicMergePatchType, []byte(patch), metav1.PatchOptions{})
	default:
		return "", fmt.Errorf("不支持的资源类型：%s", kind)
	}
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("%s %s 已触发滚动重启（%s）", kind, name, now), nil
}

// DeletePod 删除单个 Pod（由控制器重建），用于「卡住的 Pod」场景
func (s *K8SService) DeletePodByName(clusterID uint, namespace, pod string) error {
	return s.DeletePod(clusterID, namespace, pod)
}
