package service

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"strings"
	"time"

	"golang.org/x/crypto/ssh"
	"k8s.io/client-go/tools/remotecommand"
)

// termSizer 提供窗口尺寸（WebSocket 层实现，和 K8s 终端复用同一个）
type termSizer interface {
	Next() *remotecommand.TerminalSize
}

// 节点终端（P1）：SSH 交互式会话 + 容器内终端 + 容器日志
//
// 和 K8s 那边保持同一套前端交互，只是把传输从 SPDY 换成 SSH。

// SSHTerminal 打开一条 SSH 会话。
// command 为空时开交互式 shell；否则执行该命令（容器终端就是这么复用的）。
func (s *ServerService) SSHTerminal(ctx context.Context, serverID uint, command string, stdin io.Reader, stdout io.Writer, sizer termSizer) error {
	server, err := s.GetServerByID(serverID)
	if err != nil {
		return err
	}
	client, err := s.createSSHClient(server)
	if err != nil {
		return err
	}
	defer client.Close()

	session, err := client.NewSession()
	if err != nil {
		return err
	}
	defer session.Close()

	modes := ssh.TerminalModes{
		ssh.ECHO:          1,
		ssh.TTY_OP_ISPEED: 14400,
		ssh.TTY_OP_OSPEED: 14400,
	}
	// 先给个默认尺寸，前端连上后会立刻发一次真实尺寸
	if err := session.RequestPty("xterm-256color", 40, 120, modes); err != nil {
		return fmt.Errorf("申请 PTY 失败（远端可能禁用了 tty）：%w", err)
	}

	session.Stdin = stdin
	session.Stdout = stdout
	session.Stderr = stdout

	// 窗口尺寸变化 -> 通知远端
	done := make(chan struct{})
	go func() {
		defer close(done)
		for {
			size := sizer.Next()
			if size == nil {
				return
			}
			_ = session.WindowChange(int(size.Height), int(size.Width))
		}
	}()

	if command == "" {
		err = session.Shell()
	} else {
		err = session.Start(command)
	}
	if err != nil {
		return err
	}

	_ = done // 尺寸协程随 session 关闭自然退出
	return session.Wait()
}

// ContainerTerminal 进入容器（docker exec -it）
func (s *ServerService) ContainerTerminal(ctx context.Context, serverID uint, containerID string, stdin io.Reader, stdout io.Writer, sizer termSizer) error {
	cmd := fmt.Sprintf(
		"docker exec -it %s sh -c 'command -v bash >/dev/null 2>&1 && exec bash || exec sh'",
		shellQuote(containerID),
	)
	return s.SSHTerminal(ctx, serverID, cmd, stdin, stdout, sizer)
}

// ContainerLogs 取容器日志。
// since>0 时只取该时间点之后的增量（跟随最新用），此时忽略 tail。
func (s *ServerService) ContainerLogs(serverID uint, containerID string, tail int, since int64) (string, error) {
	server, err := s.GetServerByID(serverID)
	if err != nil {
		return "", err
	}
	client, err := s.createSSHClient(server)
	if err != nil {
		return "", err
	}
	defer client.Close()

	if tail <= 0 {
		tail = 500
	}
	if tail > 2000 {
		tail = 2000
	}
	session, err := client.NewSession()
	if err != nil {
		return "", err
	}
	defer session.Close()

	var cmd string
	if since > 0 {
		cmd = fmt.Sprintf("docker logs --since %d %s 2>&1", since, shellQuote(containerID))
	} else {
		cmd = fmt.Sprintf("docker logs --tail %d %s 2>&1", tail, shellQuote(containerID))
	}
	out, err := session.CombinedOutput(cmd)
	if err != nil && len(out) == 0 {
		return "", err
	}
	return string(out), nil
}

// shellQuote 单引号包裹，避免容器名/ID 里的字符被 shell 解释
func shellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// DownloadPath 打 tar 流下载节点上的文件/目录（inContainer 时走 docker exec）
func (s *ServerService) DownloadPath(serverID uint, path, containerID string) ([]byte, string, error) {
	if strings.TrimSpace(path) == "" {
		return nil, "", fmt.Errorf("路径不能为空")
	}
	server, err := s.GetServerByID(serverID)
	if err != nil {
		return nil, "", err
	}
	client, err := s.createSSHClient(server)
	if err != nil {
		return nil, "", err
	}
	defer client.Close()

	clean := strings.TrimSuffix(path, "/")
	dir, base := "/", clean
	if i := strings.LastIndex(clean, "/"); i > 0 {
		dir, base = clean[:i], clean[i+1:]
	}
	cmd := fmt.Sprintf("tar cf - -C %s %s", shellQuote(dir), shellQuote(base))
	if containerID != "" {
		// 不能靠容器里的 tar：很多精简镜像（debian-slim / alpine 的 slim 版）没装 tar，
		// 直接 docker exec tar 会返回「tar: not found」这种 100 字节的“文件”。
		// 改成 docker cp 到节点临时目录再打 tar，容器里有什么工具都不影响。
		tmp := fmt.Sprintf("/tmp/zebra-dl-%d", time.Now().UnixNano())
		cmd = fmt.Sprintf("mkdir -p %s && docker cp %s:%s %s/ && tar cf - -C %s . ; rm -rf %s",
			tmp, shellQuote(containerID), shellQuote(clean), tmp, tmp, tmp)
	}
	session, err := client.NewSession()
	if err != nil {
		return nil, "", err
	}
	defer session.Close()

	var out, errBuf bytes.Buffer
	session.Stdout = &out
	session.Stderr = &errBuf
	if err := session.Run(cmd); err != nil && out.Len() == 0 {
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

// UploadPath 把 tar 解到节点目录（inContainer 时先在节点落临时文件再 docker cp）
func (s *ServerService) UploadPath(serverID uint, dir, containerID string, data []byte) (string, error) {
	if dir == "" {
		dir = "/tmp"
	}
	server, err := s.GetServerByID(serverID)
	if err != nil {
		return "", err
	}
	client, err := s.createSSHClient(server)
	if err != nil {
		return "", err
	}
	defer client.Close()

	session, err := client.NewSession()
	if err != nil {
		return "", err
	}
	defer session.Close()

	session.Stdin = bytes.NewReader(data)
	var out bytes.Buffer
	session.Stdout = &out
	session.Stderr = &out

	if containerID == "" {
		if err := session.Run(fmt.Sprintf("tar xf - -C %s", shellQuote(dir))); err != nil {
			return "", fmt.Errorf("解包失败：%s", strings.TrimSpace(out.String()))
		}
		return fmt.Sprintf("已上传到 %s", dir), nil
	}

	// 容器：先解到节点 /tmp，再 docker cp 进去，最后清理
	tmp := fmt.Sprintf("/tmp/zebra-upload-%d", time.Now().UnixNano())
	script := strings.Join([]string{
		fmt.Sprintf("mkdir -p %s", tmp),
		fmt.Sprintf("tar xf - -C %s", tmp),
		fmt.Sprintf("docker cp %s/. %s:%s/", tmp, containerID, dir),
		fmt.Sprintf("rm -rf %s", tmp),
	}, " && ")
	if err := session.Run(script); err != nil {
		return "", fmt.Errorf("上传失败：%s", strings.TrimSpace(out.String()))
	}
	return fmt.Sprintf("已上传到容器 %s:%s", containerID, dir), nil
}
