package service

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"github.com/google/uuid"
	"strconv"
	"strings"
	"sync"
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

// ---------- 批量命令：预览 → 确认执行 ----------
//
// 为什么不是「直接执行 + 事后审计」：批量命令是一条命令打 N 台机器，
// 手滑一次就是一片机器同时中招，而且没有回滚。所以做成两段式：
//   1. POST {dry_run: true} → 返回目标清单 + 一次性确认码（5 分钟有效，绑 ids+命令）
//   2. POST {confirm_token} → 校验「同 ids、同命令、未过期」才真执行
// 这挡的不是恶意调用（那要靠权限），而是**误操作**：把命令发错机器组、把 rm 打成 rn。

type batchConfirm struct {
	key     string
	expires time.Time
}

var batchConfirmMu sync.Mutex
var batchConfirms = map[string]batchConfirm{}

func batchKey(ids []uint, command string) string {
	parts := make([]string, 0, len(ids))
	for _, id := range ids {
		parts = append(parts, strconv.Itoa(int(id)))
	}
	sum := sha256.Sum256([]byte(strings.Join(parts, ",") + "|" + command))
	return hex.EncodeToString(sum[:16])
}

// BatchPreview 返回将要执行的目标（不连 SSH），并登记一次性确认码
func (s *ServerService) BatchPreview(serverIDs []uint, command string, timeout time.Duration) ([]BatchResult, string) {
	out := make([]BatchResult, 0, len(serverIDs))
	for _, id := range serverIDs {
		res := BatchResult{ServerID: id}
		server, err := s.serverRepo.GetByID(id)
		if err != nil {
			res.Error = "服务器不存在"
		} else {
			res.ServerName = server.Name
			res.Host = fmt.Sprintf("%s:%d", server.Host, server.Port)
		}
		out = append(out, res)
	}

	token := issueBatchConfirm(serverIDs, command)
	return out, token
}

// issueBatchConfirm 登记一次性确认码（抽出来是为了单测不依赖 serverRepo）
func issueBatchConfirm(serverIDs []uint, command string) string {
	token := uuid.NewString()
	key := batchKey(serverIDs, command)
	batchConfirmMu.Lock()
	// 顺手清掉过期的，避免 map 无限增长
	for k, v := range batchConfirms {
		if time.Now().After(v.expires) {
			delete(batchConfirms, k)
		}
	}
	batchConfirms[token] = batchConfirm{key: key, expires: time.Now().Add(5 * time.Minute)}
	batchConfirmMu.Unlock()
	return token
}

// ConsumeBatchConfirm 校验并消费确认码
func ConsumeBatchConfirm(token string, serverIDs []uint, command string) error {
	key := batchKey(serverIDs, command)
	batchConfirmMu.Lock()
	defer batchConfirmMu.Unlock()
	c, ok := batchConfirms[token]
	if !ok {
		return fmt.Errorf("确认码无效或已使用：请先预览（dry_run=true）再执行")
	}
	delete(batchConfirms, token)
	if time.Now().After(c.expires) {
		return fmt.Errorf("确认码已过期（5 分钟），请重新预览")
	}
	if c.key != key {
		return fmt.Errorf("确认码与本次命令/目标不匹配：预览后又改了命令或机器？请重新预览")
	}
	return nil
}
