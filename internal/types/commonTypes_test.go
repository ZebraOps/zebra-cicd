package types

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
)

func init() {
	gin.SetMode(gin.TestMode)
}

type envelope struct {
	Code    int             `json:"code"`
	Message string          `json:"message"`
	Data    json.RawMessage `json:"data"`
}

func newCtx() (*gin.Context, *httptest.ResponseRecorder) {
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodGet, "/", nil)
	return c, w
}

func TestSuccessEnvelope(t *testing.T) {
	c, w := newCtx()
	Success(c, gin.H{"name": "calc-api"})

	if w.Code != http.StatusOK {
		t.Fatalf("HTTP = %d, want 200", w.Code)
	}

	var got envelope
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
		t.Fatalf("响应不是合法 JSON: %v", err)
	}
	if got.Code != 200 || got.Message != "success" {
		t.Fatalf("envelope = %+v, want code=200 message=success", got)
	}
	var data map[string]string
	if err := json.Unmarshal(got.Data, &data); err != nil {
		t.Fatalf("data 解析失败: %v", err)
	}
	if data["name"] != "calc-api" {
		t.Fatalf("data = %v", data)
	}
}

func TestPageSuccessEnvelope(t *testing.T) {
	c, w := newCtx()
	PageSuccess(c, 42, []string{"a", "b"})

	var got envelope
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
		t.Fatalf("响应不是合法 JSON: %v", err)
	}
	if got.Code != 200 || got.Message != "success" {
		t.Fatalf("envelope = %+v", got)
	}

	var page struct {
		Total   int64    `json:"total"`
		Records []string `json:"records"`
	}
	if err := json.Unmarshal(got.Data, &page); err != nil {
		t.Fatalf("data 解析失败: %v", err)
	}
	if page.Total != 42 || len(page.Records) != 2 || page.Records[0] != "a" {
		t.Fatalf("page = %+v", page)
	}
}

func TestErrorEnvelope(t *testing.T) {
	c, w := newCtx()
	Error(c, http.StatusBadRequest, "invalid id format")

	// HTTP 状态码与业务码一致：参数错误就是 400。
	// 以前恒 200，导致网关 4xx/5xx 统计恒为 0、监控看不见错误。
	if w.Code != http.StatusBadRequest {
		t.Fatalf("HTTP = %d, want 400", w.Code)
	}
	var got envelope
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
		t.Fatalf("响应不是合法 JSON: %v", err)
	}
	if got.Code != 400 || got.Message != "invalid id format" {
		t.Fatalf("envelope = %+v", got)
	}
	if len(got.Data) != 0 {
		t.Fatalf("错误响应不应带 data: %s", string(got.Data))
	}
}

func TestErrorWithHttpStatusEnvelope(t *testing.T) {
	c, w := newCtx()
	ErrorWithHttpStatus(c, http.StatusServiceUnavailable, 5030, "db down")

	if w.Code != http.StatusServiceUnavailable {
		t.Fatalf("HTTP = %d, want 503", w.Code)
	}
	var got envelope
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
		t.Fatalf("响应不是合法 JSON: %v", err)
	}
	if got.Code != 5030 || got.Message != "db down" {
		t.Fatalf("envelope = %+v", got)
	}
}
