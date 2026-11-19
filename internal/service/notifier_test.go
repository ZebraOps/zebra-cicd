package service

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/ZebraOps/ZebraCICD/internal/model"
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

	if err := postFeishuText(srv.URL, "hello\n世界"); err != nil {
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
	if err := postFeishuText(srv.URL, "x"); err == nil {
		t.Fatal("HTTP 500 应该返回错误")
	}
}
