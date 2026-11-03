package middleware

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
	"go.uber.org/zap/zaptest/observer"
)

func newLoggedRouter(t *testing.T) (*gin.Engine, *observer.ObservedLogs) {
	t.Helper()
	gin.SetMode(gin.TestMode)

	core, logs := observer.New(zapcore.DebugLevel)
	logger := zap.New(core)

	r := gin.New()
	r.Use(RequestLogger(logger))
	r.GET("/ok", func(c *gin.Context) { c.String(http.StatusOK, "ok") })
	r.GET("/not-found", func(c *gin.Context) { c.String(http.StatusNotFound, "nope") })
	r.GET("/boom", func(c *gin.Context) { c.String(http.StatusInternalServerError, "boom") })
	return r, logs
}

// TestRequestLogger_LevelByStatusCode 覆盖"状态码 → 日志级别"映射：
// >=500 Error，>=400 Warn，其余 Info。
func TestRequestLogger_LevelByStatusCode(t *testing.T) {
	cases := []struct {
		name        string
		path        string
		wantStatus  int
		wantLevel   zapcore.Level
		wantMessage string
	}{
		{"2xx 记 Info", "/ok", http.StatusOK, zapcore.InfoLevel, "Request processed"},
		{"4xx 记 Warn", "/not-found", http.StatusNotFound, zapcore.WarnLevel, "Client error"},
		{"5xx 记 Error", "/boom", http.StatusInternalServerError, zapcore.ErrorLevel, "Server error"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r, logs := newLoggedRouter(t)

			w := httptest.NewRecorder()
			req := httptest.NewRequest(http.MethodGet, tc.path, nil)
			req.Header.Set("User-Agent", "zebra-test-agent")
			r.ServeHTTP(w, req)

			if w.Code != tc.wantStatus {
				t.Fatalf("HTTP = %d, want %d", w.Code, tc.wantStatus)
			}
			if logs.Len() != 1 {
				t.Fatalf("日志条数 = %d, want 1", logs.Len())
			}

			entry := logs.All()[0]
			if entry.Level != tc.wantLevel {
				t.Errorf("日志级别 = %v, want %v", entry.Level, tc.wantLevel)
			}
			if entry.Message != tc.wantMessage {
				t.Errorf("日志消息 = %q, want %q", entry.Message, tc.wantMessage)
			}

			fields := entry.ContextMap()
			if got := fields["status"]; got != int64(tc.wantStatus) {
				t.Errorf("status 字段 = %v, want %d", got, tc.wantStatus)
			}
			if got := fields["method"]; got != http.MethodGet {
				t.Errorf("method 字段 = %v", got)
			}
			if got := fields["path"]; got != tc.path {
				t.Errorf("path 字段 = %v, want %s", got, tc.path)
			}
			if got := fields["user_agent"]; got != "zebra-test-agent" {
				t.Errorf("user_agent 字段 = %v", got)
			}
			if _, ok := fields["duration"]; !ok {
				t.Error("缺少 duration 字段")
			}
		})
	}
}

func TestRequestLogger_PreservesRequestBody(t *testing.T) {
	gin.SetMode(gin.TestMode)
	core, _ := observer.New(zapcore.DebugLevel)

	var bodySeenByHandler string
	r := gin.New()
	r.Use(RequestLogger(zap.New(core)))
	r.POST("/echo", func(c *gin.Context) {
		buf := new(bytes.Buffer)
		_, _ = buf.ReadFrom(c.Request.Body)
		bodySeenByHandler = buf.String()
		c.String(http.StatusOK, bodySeenByHandler)
	})

	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/echo", bytes.NewBufferString(`{"task_id":7}`))
	r.ServeHTTP(w, req)

	const want = `{"task_id":7}`
	if bodySeenByHandler != want {
		t.Fatalf("handler 读到的 body = %q, want %q", bodySeenByHandler, want)
	}
	if w.Body.String() != want {
		t.Fatalf("响应 = %q, want %q", w.Body.String(), want)
	}
}

func TestBodyLogWriter(t *testing.T) {
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	buf := bytes.NewBufferString("")
	w := &BodyLogWriter{body: buf, ResponseWriter: c.Writer}

	n, err := w.Write([]byte("hello"))
	if err != nil {
		t.Fatalf("Write: %v", err)
	}
	if n != 5 {
		t.Fatalf("Write 返回 %d, want 5", n)
	}
	if buf.String() != "hello" {
		t.Fatalf("捕获的 body = %q", buf.String())
	}
	if rec.Body.String() != "hello" {
		t.Fatalf("透传的 body = %q", rec.Body.String())
	}
}
