package service

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/ZebraOps/ZebraCICD/internal/model"
	"github.com/ZebraOps/ZebraCICD/internal/platformconfig"
	"github.com/ZebraOps/ZebraCICD/pkg/log"
)

// 发布结果通知（飞书自定义机器人）。
//
// 为什么值得做：发布是「发起后几分钟才出结果」的操作，人不会盯着页面。
// 失败时没人及时知道，等于失败白失败——下次照样发同样的错。
//
// 设计取舍：
//   - 只走 webhook（不申请应用、不要 token），运维自己建个群机器人就能用；
//   - 配置为空 = 不发，不报错：本地栈默认就没有 webhook；
//   - 发送失败只记日志，绝不回滚任务状态——通知是附属品，不能反过来影响发布。
const (
	keyNotifyWebhook = "cicd.notify.feishu_webhook"
	keyNotifyOnDone  = "cicd.notify.on_finish"
)

// notifyTaskFinished 任务到终态后发一条飞书消息（异步调用，调用方 go 出去）。
func (s *DeployService) notifyTaskFinished(taskID uint) {
	defer func() {
		if r := recover(); r != nil {
			log.S().Errorf("Task %d 通知 panic: %v", taskID, r)
		}
	}()

	webhook := strings.TrimSpace(platformconfig.String(keyNotifyWebhook, os.Getenv("ZEBRA_FEISHU_WEBHOOK")))
	if webhook == "" {
		return
	}
	if !platformconfig.Bool(keyNotifyOnDone, true) {
		return
	}

	var task model.DeployTask
	if err := s.db.First(&task, taskID).Error; err != nil {
		log.S().Warnf("Task %d 通知：读不到任务，跳过: %v", taskID, err)
		return
	}

	text := s.composeTaskMessage(&task)
	if err := postFeishuText(webhook, text); err != nil {
		log.S().Warnf("Task %d 通知发送失败: %v", taskID, err)
	}
}

// composeTaskMessage 拼一条人一眼能看懂的消息。
// 失败时必须带上失败原因：只说「失败」等于没说。
func (s *DeployService) composeTaskMessage(t *model.DeployTask) string {
	icon := map[string]string{
		TaskStatusSuccess:   "✅",
		TaskStatusFailed:    "❌",
		TaskStatusCancelled:       "⛔",
		TaskStatusPendingApproval: "⏳",
	}[t.Status]
	if icon == "" {
		icon = "ℹ️"
	}

	// db 可能为 nil（单测里构造的 DeployService）：拿不到名字就退回显示 id，
	// 不要因为"查不到名字"让整条通知失败。
	appName := fmt.Sprintf("应用#%d", t.ProjectID)
	if s.db != nil {
		var app model.Application
		if err := s.db.First(&app, t.ProjectID).Error; err == nil && app.EName != "" {
			appName = app.EName
		}
	}
	envName := fmt.Sprintf("环境#%d", t.EnvID)
	if s.db != nil {
		var env model.Environment
		if err := s.db.First(&env, t.EnvID).Error; err == nil && env.Name != "" {
			envName = env.Name
		}
	}

	cost := ""
	if !t.StartedAt.IsZero() {
		end := t.FinishedAt
		if end.IsZero() {
			end = time.Now()
		}
		cost = fmt.Sprintf("，耗时 %s", end.Sub(t.StartedAt).Round(time.Second))
	}

	lines := []string{
		fmt.Sprintf("%s 发布%s：%s → %s", icon, statusWord(t.Status), appName, envName),
		fmt.Sprintf("镜像：%s", t.ImageTag),
		fmt.Sprintf("发起人：%s%s", defaultStr(t.Operator, "未知"), cost),
		fmt.Sprintf("任务：#%d", t.ID),
	}
	if t.Status == TaskStatusFailed && t.Message != "" {
		lines = append(lines, fmt.Sprintf("原因：%s", t.Message))
	}
	return strings.Join(lines, "\n")
}

func statusWord(status string) string {
	switch status {
	case TaskStatusSuccess:
		return "成功"
	case TaskStatusFailed:
		return "失败"
	case TaskStatusCancelled:
		return "已取消"
	case TaskStatusPendingApproval:
		return "待审批"
	}
	return status
}

func defaultStr(v, def string) string {
	if strings.TrimSpace(v) == "" {
		return def
	}
	return v
}

// postFeishuText 往自定义机器人发一条纯文本消息。
func postFeishuText(webhook, text string) error {
	payload, err := json.Marshal(map[string]any{
		"msg_type": "text",
		"content":  map[string]string{"text": text},
	})
	if err != nil {
		return err
	}
	client := &http.Client{Timeout: 8 * time.Second}
	resp, err := client.Post(webhook, "application/json", bytes.NewReader(payload))
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		return fmt.Errorf("飞书返回 HTTP %d", resp.StatusCode)
	}
	return nil
}
