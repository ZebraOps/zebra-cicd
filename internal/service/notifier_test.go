package service

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"

	"strings"
	"testing"
	"time"

	"github.com/ZebraOps/zebra-cicd/internal/model"
)

// 发布结果通知的单元测试：只测「拼出来的话对不对」和「发送失败不会把发布判成失败」。
// 真实 webhook 不在测试里打（会往群里发垃圾消息）。
func TestComposeTaskMessage(t *testing.T) {
	svc := &DeployService{}
	start := time.Now().Add(-95 * time.Second)
	task := &model.DeployTask{
		ImageTag:  "v1.2.3",
		Operator:  "chenwenming",
		StartedAt: start,
		FinishedAt: time.Now(),
	}
	task.ID = 42
	task.Status = TaskStatusFailed
	task.Message = "健康检查失败：GET /health 返回 502"

	msg := svc.composeTaskMessage(task)
	for _, want := range []string{"❌", "chenwenming", "v1.2.3", "#42", "健康检查失败", "耗时 1m3"} {
		if !strings.Contains(msg, want) {
			t.Fatalf("消息缺少 %q：\n%s", want, msg)
		}
	}

	task.Status = TaskStatusSuccess
	if msg := svc.composeTaskMessage(task); !strings.Contains(msg, "✅") {
		t.Fatalf("成功状态图标不对：\n%s", msg)
	}
}

// 发送到假服务：断言 payload 是飞书文本格式
func TestPostFeishuText(t *testing.T) {
	var got map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(raw, &got)
		w.WriteHeader(200)
		_, _ = w.Write([]byte(`{"code":0}`))
	}))
	defer srv.Close()

	if err := postFeishuText(srv.URL, "", "hello\n世界"); err != nil {
		t.Fatalf("发送失败: %v", err)
	}
	if got["msg_type"] != "text" {
		t.Fatalf("msg_type 应为 text，实际 %v", got["msg_type"])
	}
	content, _ := got["content"].(map[string]any)
	if content["text"] != "hello\n世界" {
		t.Fatalf("正文不对: %v", content)
	}
}

// 非 2xx 要返回错误（调用方据此记日志，但不影响任务状态）
func TestPostFeishuTextReportsHTTPError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(500)
	}))
	defer srv.Close()
	if err := postFeishuText(srv.URL, "", "x"); err == nil {
		t.Fatal("HTTP 500 应该返回错误")
	}
}

// 签名：payload 要带 timestamp + sign，且 sign 与飞书算法一致
func TestPostFeishuTextSignsWhenSecretSet(t *testing.T) {
	var got map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(raw, &got)
		_, _ = w.Write([]byte(`{"code":0,"msg":"success"}`))
	}))
	defer srv.Close()

	secret := "test-secret-123"
	if err := postFeishuText(srv.URL, secret, "hi"); err != nil {
		t.Fatalf("发送失败: %v", err)
	}
	tsStr, _ := got["timestamp"].(string)
	sign, _ := got["sign"].(string)
	if tsStr == "" || sign == "" {
		t.Fatalf("带 secret 时必须带 timestamp/sign，实际 %v", got)
	}
	ts, err := strconv.ParseInt(tsStr, 10, 64)
	if err != nil {
		t.Fatalf("timestamp 不是整数: %v", tsStr)
	}
	if want := feishuSign(secret, ts); sign != want {
		t.Fatalf("sign 不匹配：got %s want %s", sign, want)
	}
}

// 不带 secret 时不该带签名字段（机器人没开校验，带错签反而可能被拒）
func TestPostFeishuTextNoSignWithoutSecret(t *testing.T) {
	var got map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(raw, &got)
		_, _ = w.Write([]byte(`{"code":0}`))
	}))
	defer srv.Close()

	if err := postFeishuText(srv.URL, "", "hi"); err != nil {
		t.Fatalf("发送失败: %v", err)
	}
	if _, ok := got["sign"]; ok {
		t.Fatalf("没配 secret 不该带 sign: %v", got)
	}
}

// 飞书业务错误（签名不匹配）返回 HTTP 200，只有响应体 code 非 0 —— 必须报错
func TestPostFeishuTextReportsBodyCodeError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"code":19021,"msg":"sign match fail or timestamp is not within one hour from current time"}`))
	}))
	defer srv.Close()

	err := postFeishuText(srv.URL, "wrong-secret", "x")
	if err == nil {
		t.Fatal("HTTP 200 + code=19021 必须返回错误，否则签名错会被当成发送成功")
	}
	if !strings.Contains(err.Error(), "19021") {
		t.Fatalf("错误信息要带飞书 code，实际: %v", err)
	}
}
