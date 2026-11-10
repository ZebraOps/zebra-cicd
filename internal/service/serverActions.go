package service

import (
	"fmt"
	"strings"
	"time"

	"golang.org/x/crypto/ssh"
)

// 容器生命周期动作白名单。只允许这三个，其它一律拒绝——
// 这个接口拿到的是 root shell 级别的能力，不能开放任意命令。
var allowedContainerActions = map[string]string{
	"start":   "docker start %s",
	"stop":    "docker stop %s",
	"restart": "docker restart %s",
}

// ContainerAction 对某个容器执行 start / stop / restart
func (s *ServerService) ContainerAction(serverID uint, containerID, action string) (string, error) {
	tpl, ok := allowedContainerActions[action]
	if !ok {
		return "", fmt.Errorf("不支持的动作: %s（仅支持 start / stop / restart）", action)
	}
	if strings.TrimSpace(containerID) == "" {
		return "", fmt.Errorf("容器 ID 不能为空")
	}
	server, err := s.serverRepo.GetByID(serverID)
	if err != nil {
		return "", fmt.Errorf("服务器不存在: %w", err)
	}
	client, err := s.createSSHClient(server)
	if err != nil {
		return "", fmt.Errorf("SSH 连接失败: %w", err)
	}
	defer client.Close()
	session, err := client.NewSession()
	if err != nil {
		return "", err
	}
	defer session.Close()

	cmd := fmt.Sprintf(tpl, shellQuote(containerID))
	out, err := session.CombinedOutput(cmd)
	if err != nil {
		return strings.TrimSpace(string(out)), fmt.Errorf("执行失败: %w", err)
	}
	return strings.TrimSpace(string(out)), nil
}

// BatchResult 批量命令在单台机器上的结果
type BatchResult struct {
	ServerID   uint   `json:"server_id"`
	ServerName string `json:"server_name"`
	Host       string `json:"host"`
	Output     string `json:"output"`
	Error      string `json:"error,omitempty"`
	DurationMs int64  `json:"duration_ms"`
}

// BatchCommand 在一批机器上执行同一条命令（只读排查用；不返回退出码以外的语义）
func (s *ServerService) BatchCommand(serverIDs []uint, command string, timeout time.Duration) []BatchResult {
	out := make([]BatchResult, 0, len(serverIDs))
	if strings.TrimSpace(command) == "" {
		return out
	}
	if timeout <= 0 || timeout > 300*time.Second {
		timeout = 60 * time.Second
	}
	for _, id := range serverIDs {
		res := BatchResult{ServerID: id}
		server, err := s.serverRepo.GetByID(id)
		if err != nil {
			res.Error = "服务器不存在"
			out = append(out, res)
			continue
		}
		res.ServerName = server.Name
		res.Host = fmt.Sprintf("%s:%d", server.Host, server.Port)

		start := time.Now()
		client, err := s.createSSHClient(server)
		if err != nil {
			res.Error = "SSH 连接失败: " + err.Error()
			res.DurationMs = time.Since(start).Milliseconds()
			out = append(out, res)
			continue
		}
		session, err := client.NewSession()
		if err != nil {
			client.Close()
			res.Error = err.Error()
			res.DurationMs = time.Since(start).Milliseconds()
			out = append(out, res)
			continue
		}

		done := make(chan struct{})
		var combined []byte
		var runErr error
		go func() {
			combined, runErr = session.CombinedOutput(command)
			close(done)
		}()
		select {
		case <-done:
		case <-time.After(timeout):
			_ = session.Signal(ssh.SIGKILL)
			_ = session.Close()
			res.Error = fmt.Sprintf("超时（%s）", timeout)
		}
		if res.Error == "" && runErr != nil {
			res.Error = runErr.Error()
		}
		res.Output = truncateRunes(string(combined), 8000)
		res.DurationMs = time.Since(start).Milliseconds()

		session.Close()
		client.Close()
		out = append(out, res)
	}
	return out
}

func truncateRunes(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n]) + "\n…（输出已截断）"
}
