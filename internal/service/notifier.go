package service

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/ZebraOps/zebra-cicd/internal/model"
	"github.com/ZebraOps/zebra-cicd/internal/platformconfig"
	"github.com/ZebraOps/zebra-cicd/pkg/log"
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
	keyNotifySecret  = "cicd.notify.feishu_secret"
)

// notifySecret 签名密钥。留空 = 机器人没开签名校验，请求里不带 timestamp/sign。
func notifySecret() string {
	return strings.TrimSpace(platformconfig.String(keyNotifySecret, os.Getenv("ZEBRA_FEISHU_SECRET")))
}

// TestNotify 供「测试通知」按钮调用：按当前配置真发一条。
// 返回的 error 会原样显示给用户——签名错、关键词不匹配、webhook 失效
// 都必须在这里暴露，否则用户只能等下次真实发布失败才发现通知根本发不出去。
func TestNotify() error {
	// 必须绕过 30 秒配置缓存：用户刚点保存就来测，缓存里还是旧值
	platformconfig.Invalidate()
	webhook := strings.TrimSpace(platformconfig.String(keyNotifyWebhook, os.Getenv("ZEBRA_FEISHU_WEBHOOK")))
	if webhook == "" {
		return fmt.Errorf("还没配置飞书机器人 Webhook（平台配置 → 通知）")
	}
	secret := notifySecret()
	signed := "未启用签名校验"
	if secret != "" {
		signed = "已带签名"
	}
	text := fmt.Sprintf("🔔 发布通知测试\n%s\n来自：ZebraOPS 平台配置\n如果看到这条消息，说明 webhook %s 可用", time.Now().Format("2006-01-02 15:04:05"), signed)
	return postFeishuText(webhook, secret, text)
}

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
	if err := postFeishuText(webhook, notifySecret(), text); err != nil {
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

// feishuSign 计算自定义机器人「签名校验」的 sign。
//
// 飞书的算法是 hmac_sha256(key=timestamp+"\n"+secret, msg="")，再 base64。
// 注意 key 是拼好的整串，消息体为空——写成 key=secret、msg=timestamp 会永远验不过。
func feishuSign(secret string, ts int64) string {
	stringToSign := fmt.Sprintf("%d\n%s", ts, secret)
	mac := hmac.New(sha256.New, []byte(stringToSign))
	return base64.StdEncoding.EncodeToString(mac.Sum(nil))
}

// postFeishuText 往自定义机器人发一条纯文本消息。
// secret 非空时按飞书要求带上 timestamp + sign。
func postFeishuText(webhook, secret, text string) error {
	body := map[string]any{
		"msg_type": "text",
		"content":  map[string]string{"text": text},
	}
	if strings.TrimSpace(secret) != "" {
		ts := time.Now().Unix()
		body["timestamp"] = fmt.Sprintf("%d", ts)
		body["sign"] = feishuSign(secret, ts)
	}
	payload, err := json.Marshal(body)
	if err != nil {
		return err
	}
	client := &http.Client{Timeout: 8 * time.Second}
	resp, err := client.Post(webhook, "application/json", bytes.NewReader(payload))
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
	if resp.StatusCode >= 300 {
		return fmt.Errorf("飞书返回 HTTP %d: %s", resp.StatusCode, clipStr(string(raw), 200))
	}
	// 飞书签名错、关键词不匹配等业务错误都返回 HTTP 200，真码在响应体里：
	// 只看状态码会把「一条都没发出去」当成发送成功。
	var r struct {
		Code       *int   `json:"code"`
		Msg        string `json:"msg"`
		StatusCode *int   `json:"StatusCode"`
		StatusMsg  string `json:"StatusMessage"`
	}
	if err := json.Unmarshal(raw, &r); err == nil {
		if r.Code != nil && *r.Code != 0 {
			return fmt.Errorf("飞书拒绝（code=%d）：%s", *r.Code, r.Msg)
		}
		if r.StatusCode != nil && *r.StatusCode != 0 {
			return fmt.Errorf("飞书拒绝（code=%d）：%s", *r.StatusCode, r.StatusMsg)
		}
	}
	return nil
}

func clipStr(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "…"
}
