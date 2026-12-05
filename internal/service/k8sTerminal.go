package service

import (
	"archive/tar"
	"bytes"
	"context"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/ZebraOps/zebra-cicd/internal/core"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/client-go/kubernetes/scheme"
	"k8s.io/client-go/tools/remotecommand"
)

// 交互式终端 + 文件上传下载
//
// 和 ExecPod 的区别：那边是「一条命令跑完拿输出」，这里是 TTY 长连接，
// 前端用 xterm.js 渲染，能做 vim/top 之类的交互。风险更高，所以：
//   - 只在 Pod 抽屉里开
//   - 会话硬超时 10 分钟由前端/后端共同兜底
//   - 命令内容不逐字符审计（做不到），改为记录「谁在什么时候打开了哪个容器的终端」

// TerminalIO 由 WebSocket 层实现：Write 写屏幕，Read 读键盘
type TerminalIO struct {
	Stdin  io.Reader
	Stdout io.Writer
	Queue  remotecommand.TerminalSizeQueue
}

// PodTerminal 建立 TTY 会话，阻塞直到会话结束
func (s *K8SService) PodTerminal(ctx context.Context, clusterID uint, namespace, pod, container, shell string, tio TerminalIO) error {
	cluster, err := s.clusterRepo.GetByID(clusterID)
	if err != nil {
		return err
	}
	clientset, err := s.createK8sClient(cluster)
	if err != nil {
		return err
	}
	cfg, err := core.NewRestConfigFromClusterConfig(cluster.ApiServer, cluster.CaCert,
		cluster.ClientCert, cluster.ClientKey, cluster.Token, cluster.SkipVerify)
	if err != nil {
		return err
	}

	if shell == "" {
		shell = "/bin/sh"
	}
	// 优先 bash，容器里没有就退回 sh：直接 exec bash 会在精简镜像里直接失败
	cmd := []string{"/bin/sh", "-c", fmt.Sprintf("command -v bash >/dev/null 2>&1 && exec bash || exec %s", shell)}

	req := clientset.CoreV1().RESTClient().Post().
		Resource("pods").Name(pod).Namespace(namespace).SubResource("exec").
		VersionedParams(&corev1.PodExecOptions{
			Container: container,
			Command:   cmd,
			Stdin:     true,
			Stdout:    true,
			Stderr:    true,
			TTY:       true,
		}, scheme.ParameterCodec)

	// kubelet 会从 URL 参数里取 TERM 塞进容器环境。不传的话容器里 TERM 是空/dumb，
	// bash 判定「终端不支持颜色」，于是 ls、git、kubectl 全都不上色 —— 前端看起来就是「没色彩」。
	// 顺序有讲究：Param 必须在 URL() 之前，否则不会进 query。
	req.Param("TERM", "xterm-256color")

	exec, err := remotecommand.NewSPDYExecutor(cfg, "POST", req.URL())
	if err != nil {
		return err
	}

	ctx, cancel := context.WithTimeout(ctx, 10*time.Minute)
	defer cancel()

	return exec.StreamWithContext(ctx, remotecommand.StreamOptions{
		Stdin:             tio.Stdin,
		Stdout:            tio.Stdout,
		Stderr:            tio.Stdout,
		Tty:               true,
		TerminalSizeQueue: tio.Queue,
	})
}

// DownloadTar 把容器内某个路径打成 tar 流返回（文件或目录都能用）
func (s *K8SService) DownloadTar(clusterID uint, namespace, pod, container, path string) ([]byte, string, error) {
	if strings.TrimSpace(path) == "" {
		return nil, "", fmt.Errorf("路径不能为空")
	}
	cluster, err := s.clusterRepo.GetByID(clusterID)
	if err != nil {
		return nil, "", err
	}
	clientset, err := s.createK8sClient(cluster)
	if err != nil {
		return nil, "", err
	}
	cfg, err := core.NewRestConfigFromClusterConfig(cluster.ApiServer, cluster.CaCert,
		cluster.ClientCert, cluster.ClientKey, cluster.Token, cluster.SkipVerify)
	if err != nil {
		return nil, "", err
	}

	// 目录取父目录做 -C，这样 tar 里保留原始文件名
	clean := strings.TrimSuffix(path, "/")
	dir, base := "/", clean
	if idx := strings.LastIndex(clean, "/"); idx > 0 {
		dir, base = clean[:idx], clean[idx+1:]
	}

	req := clientset.CoreV1().RESTClient().Post().
		Resource("pods").Name(pod).Namespace(namespace).SubResource("exec").
		VersionedParams(&corev1.PodExecOptions{
			Container: container,
			Command:   []string{"tar", "cf", "-", "-C", dir, base},
			Stdout:    true,
			Stderr:    true,
		}, scheme.ParameterCodec)

	exec, err := remotecommand.NewSPDYExecutor(cfg, "POST", req.URL())
	if err != nil {
		return nil, "", err
	}
	var out, errBuf bytes.Buffer
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	if err := exec.StreamWithContext(ctx, remotecommand.StreamOptions{
		Stdout: &out,
		Stderr: &errBuf,
	}); err != nil {
		return nil, "", fmt.Errorf("打包失败：%s", strings.TrimSpace(errBuf.String()))
	}
	if out.Len() == 0 {
		return nil, "", fmt.Errorf("路径不存在或为空：%s", path)
	}
	name := base
	if name == "" || name == "." {
		name = "root"
	}
	return out.Bytes(), name + ".tar", nil
}

// UploadTar 把 tar 流解到容器内指定目录
func (s *K8SService) UploadTar(clusterID uint, namespace, pod, container, dir string, data []byte) (string, error) {
	if dir == "" {
		dir = "/tmp"
	}
	cluster, err := s.clusterRepo.GetByID(clusterID)
	if err != nil {
		return "", err
	}
	clientset, err := s.createK8sClient(cluster)
	if err != nil {
		return "", err
	}
	cfg, err := core.NewRestConfigFromClusterConfig(cluster.ApiServer, cluster.CaCert,
		cluster.ClientCert, cluster.ClientKey, cluster.Token, cluster.SkipVerify)
	if err != nil {
		return "", err
	}

	req := clientset.CoreV1().RESTClient().Post().
		Resource("pods").Name(pod).Namespace(namespace).SubResource("exec").
		VersionedParams(&corev1.PodExecOptions{
			Container: container,
			Command:   []string{"tar", "xf", "-", "-C", dir},
			Stdin:     true,
			Stdout:    true,
			Stderr:    true,
		}, scheme.ParameterCodec)

	exec, err := remotecommand.NewSPDYExecutor(cfg, "POST", req.URL())
	if err != nil {
		return "", err
	}
	var out bytes.Buffer
	ctx, cancel := context.WithTimeout(context.Background(), 120*time.Second)
	defer cancel()
	if err := exec.StreamWithContext(ctx, remotecommand.StreamOptions{
		Stdin:  bytes.NewReader(data),
		Stdout: &out,
		Stderr: &out,
	}); err != nil {
		return "", fmt.Errorf("解包失败：%s", strings.TrimSpace(out.String()))
	}
	return fmt.Sprintf("已上传到 %s", dir), nil
}

// TarSingleFile 把单个文件打包成 tar（上传用：容器里解 tar 比逐字节写更稳）
func TarSingleFile(name string, content []byte) ([]byte, error) {
	var buf bytes.Buffer
	tw := tar.NewWriter(&buf)
	hdr := &tar.Header{
		Name:    name,
		Mode:    0644,
		Size:    int64(len(content)),
		ModTime: time.Now(),
	}
	if err := tw.WriteHeader(hdr); err != nil {
		return nil, err
	}
	if _, err := tw.Write(content); err != nil {
		return nil, err
	}
	if err := tw.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}
