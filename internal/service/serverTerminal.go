package service

import (
	"context"
	"fmt"
	"io"
	"strings"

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

// ContainerLogs 取容器日志（docker logs --tail）
func (s *ServerService) ContainerLogs(serverID uint, containerID string, tail int) (string, error) {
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

	out, err := session.CombinedOutput(fmt.Sprintf("docker logs --tail %d %s 2>&1", tail, shellQuote(containerID)))
	if err != nil && len(out) == 0 {
		return "", err
	}
	return string(out), nil
}

// shellQuote 单引号包裹，避免容器名/ID 里的字符被 shell 解释
func shellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}
