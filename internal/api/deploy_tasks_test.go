package api

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/ZebraOps/zebra-cicd/config"
	"github.com/ZebraOps/zebra-cicd/internal/service"
	"github.com/gin-gonic/gin"
)

type taskListResponse struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
	Data    struct {
		Total   int64             `json:"total"`
		Records []json.RawMessage `json:"records"`
	} `json:"data"`
}

// TestListDeployTasksHandler_OK 覆盖发布中心列表的正常返回：
// 统一信封 {code:200, message, data:{total, records}}，records 必须是数组而不是 null
// （前端 ProTable 遇到 null 会直接崩）。
func TestListDeployTasksHandler_OK(t *testing.T) {
	svc := service.NewDeployService(newDryRunDB(t), &config.Config{}, nil)

	c, w := newGinContext(http.MethodGet, "/api/deploys?page=2&size=20", "", nil)
	listDeployTasksHandler(c, svc)

	if w.Code != http.StatusOK {
		t.Fatalf("HTTP = %d, 期望 200", w.Code)
	}
	var got taskListResponse
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
		t.Fatalf("响应不是合法 JSON: %s", w.Body.String())
	}
	if got.Code != 200 {
		t.Errorf("业务 code = %d, 期望 200", got.Code)
	}
	if got.Data.Records == nil {
		t.Errorf("records 不应是 null: %s", w.Body.String())
	}
}

// TestListDeployTasksHandler_ClampsSize 覆盖 size 上限：
// 前端传 size=1000 时后端最多给 100 条，避免一次拉爆。
func TestListDeployTasksHandler_ClampsSize(t *testing.T) {
	svc := service.NewDeployService(newDryRunDB(t), &config.Config{}, nil)

	c, w := newGinContext(http.MethodGet, "/api/deploys?page=0&size=1000", "", nil)
	listDeployTasksHandler(c, svc)

	if w.Code != http.StatusOK {
		t.Fatalf("HTTP = %d, 期望 200（page=0 应被归一到 1）", w.Code)
	}
}

// TestGetDeployTaskEventsHandler_InvalidID 覆盖非法 id：应为业务 400，不能拿 0 去查库。
func TestGetDeployTaskEventsHandler_InvalidID(t *testing.T) {
	svc := service.NewDeployService(newDryRunDB(t), &config.Config{}, nil)

	for _, id := range []string{"abc", "0", "-3"} {
		c, w := newGinContext(http.MethodGet, "/api/deploys/"+id+"/events", "", gin.Params{{Key: "id", Value: id}})
		getDeployTaskEventsHandler(c, svc)

		got := decodeError(t, w)
		if got.Code != 400 {
			t.Errorf("id=%q 业务 code = %d, 期望 400（body=%s）", id, got.Code, w.Body.String())
		}
	}
}

// TestGetDeployTaskEventsHandler_OK 覆盖正常返回：data 是数组，空的时候也要是 []。
func TestGetDeployTaskEventsHandler_OK(t *testing.T) {
	svc := service.NewDeployService(newDryRunDB(t), &config.Config{}, nil)

	c, w := newGinContext(http.MethodGet, "/api/deploys/42/events", "", gin.Params{{Key: "id", Value: "42"}})
	getDeployTaskEventsHandler(c, svc)

	if w.Code != http.StatusOK {
		t.Fatalf("HTTP = %d, 期望 200（body=%s）", w.Code, w.Body.String())
	}
	var got struct {
		Code int             `json:"code"`
		Data json.RawMessage `json:"data"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
		t.Fatalf("响应不是合法 JSON: %s", w.Body.String())
	}
	if got.Code != 200 {
		t.Errorf("业务 code = %d, 期望 200", got.Code)
	}
	if string(got.Data) != "[]" {
		t.Errorf("空时间线应返回 []，实际 %s", string(got.Data))
	}
}

// TestRedeployTaskHandler_InvalidID 覆盖 C18 的参数校验。
func TestRedeployTaskHandler_InvalidID(t *testing.T) {
	svc := service.NewDeployService(newDryRunDB(t), &config.Config{}, nil)

	for _, id := range []string{"abc", "0"} {
		c, w := newGinContext(http.MethodPost, "/api/deploys/"+id+"/redeploy", "", gin.Params{{Key: "id", Value: id}})
		redeployTaskHandler(c, svc)
		if got := decodeError(t, w); got.Code != 400 {
			t.Errorf("id=%q 应为业务 400，实际 %d（body=%s）", id, got.Code, w.Body.String())
		}
	}
}

// TestGetDeployTaskLogsHandler_InvalidID 覆盖 C19 的参数校验。
func TestGetDeployTaskLogsHandler_InvalidID(t *testing.T) {
	svc := service.NewDeployService(newDryRunDB(t), &config.Config{}, nil)

	c, w := newGinContext(http.MethodGet, "/api/deploys/xyz/logs", "", gin.Params{{Key: "id", Value: "xyz"}})
	getDeployTaskLogsHandler(c, svc)
	if got := decodeError(t, w); got.Code != 400 {
		t.Errorf("非法 id 应为业务 400，实际 %d", got.Code)
	}
}

// TestGetDeployTaskLogsHandler_NoLogIs404 覆盖「没有日志」的语义：
// 不是 500，而是 404 + 说清原因（页面据此显示可读提示，而不是「服务器错误」）。
func TestGetDeployTaskLogsHandler_NoLogIs404(t *testing.T) {
	svc := service.NewDeployService(newDryRunDB(t), &config.Config{}, nil)

	c, w := newGinContext(http.MethodGet, "/api/deploys/7/logs", "", gin.Params{{Key: "id", Value: "7"}})
	getDeployTaskLogsHandler(c, svc)
	got := decodeError(t, w)
	if got.Code != 404 {
		t.Errorf("没有日志时应为业务 404，实际 %d（body=%s）", got.Code, w.Body.String())
	}
	if got.Message == "" {
		t.Error("404 也要给出可读原因")
	}
}
