package api

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/ZebraOps/zebra-cicd/internal/handler"
	"github.com/ZebraOps/zebra-cicd/internal/service"
	"github.com/gin-gonic/gin"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
)

// newDryRunDB 构造一个「只拼 SQL、不执行」的 GORM 句柄（与 service 包的测试替身同思路），
// 供更新类 handler 先过 GetByID 再进入待测分支。
func newDryRunDB(t *testing.T) *gorm.DB {
	t.Helper()

	db, err := gorm.Open(
		postgres.New(postgres.Config{DSN: "host=127.0.0.1 port=1 user=test dbname=test sslmode=disable"}),
		&gorm.Config{DryRun: true, DisableAutomaticPing: true},
	)
	if err != nil {
		t.Fatalf("构造 dry-run gorm 句柄失败: %v", err)
	}
	return db
}

func newDeploymentTemplateService(t *testing.T) *service.DeploymentTemplateService {
	t.Helper()

	db := newDryRunDB(t)
	return service.NewDeploymentTemplateService(
		handler.NewDeploymentTemplateRepository(db),
		handler.NewDeploymentTemplateHistoryRepository(db),
	)
}

func invalidTemplateBodies() []struct {
	name        string
	content     string
	wantMessage string
} {
	const missingSelector = `apiVersion: apps/v1
kind: Deployment
metadata:
  name: calc-api
spec:
  template:
    metadata:
      labels:
        app: calc-api
    spec:
      containers:
        - name: calc-api
          image: calc-api:v1
`
	const selectorMismatch = `apiVersion: apps/v1
kind: Deployment
metadata:
  name: calc-api
spec:
  selector:
    matchLabels:
      app: calc-api
  template:
    metadata:
      labels:
        app: other-api
    spec:
      containers:
        - name: calc-api
          image: calc-api:v1
`
	return []struct {
		name        string
		content     string
		wantMessage string
	}{
		{name: "缺少 spec.selector", content: missingSelector, wantMessage: "缺少 spec.selector"},
		{name: "selector 与 Pod 标签不匹配", content: selectorMismatch, wantMessage: "不匹配"},
		{name: "不是 Deployment", content: "apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: cfg\n", wantMessage: "未找到 kind: Deployment"},
		{name: "YAML 解析不了", content: "kind: Deployment\nspec: [oops", wantMessage: "解析失败"},
		{name: "内容为空", content: "   ", wantMessage: "不能为空"},
	}
}

func templateBody(t *testing.T, content string) string {
	t.Helper()
	raw, err := json.Marshal(map[string]string{
		"name":    "calc-api-tpl",
		"content": content,
	})
	if err != nil {
		t.Fatalf("构造请求体失败: %v", err)
	}
	return string(raw)
}

// TestCreateDeploymentTemplateHandler_RejectsInvalidContent 覆盖 C10：
// 脏模板必须在落库前被拒，返回统一契约的 HTTP 200 + 业务 code 400（不是字面 HTTP 400）。
// svc 传 nil：校验若发生在落库之后，这里会直接 nil pointer panic。
func TestCreateDeploymentTemplateHandler_RejectsInvalidContent(t *testing.T) {
	for _, tc := range invalidTemplateBodies() {
		t.Run(tc.name, func(t *testing.T) {
			c, w := newGinContext(http.MethodPost, "/api/templates/deployment", templateBody(t, tc.content), nil)
			CreateDeploymentTemplateHandler(c, nil)

			if w.Code != http.StatusBadRequest {
				t.Fatalf("HTTP = %d, want 400（HTTP 状态码与业务码一致）", w.Code)
			}
			got := decodeError(t, w)
			if got.Code != http.StatusBadRequest {
				t.Fatalf("业务 code = %d, want 400 (body=%s)", got.Code, w.Body.String())
			}
			if !strings.Contains(got.Message, tc.wantMessage) {
				t.Fatalf("message = %q, 应包含 %q", got.Message, tc.wantMessage)
			}
			if !strings.Contains(got.Message, "失败") && !strings.Contains(got.Message, "模板") &&
				!strings.Contains(got.Message, "Deployment") {
				t.Fatalf("message = %q, 应为可读的中文提示", got.Message)
			}
		})
	}
}

// TestUpdateDeploymentTemplateHandler_RejectsInvalidContent 覆盖 C10 的更新路径：
// 校验的是「合并后要入库的内容」，同样返回业务 400，且不进入更新流程。
func TestUpdateDeploymentTemplateHandler_RejectsInvalidContent(t *testing.T) {
	svc := newDeploymentTemplateService(t)

	for _, tc := range invalidTemplateBodies() {
		t.Run(tc.name, func(t *testing.T) {
			c, w := newGinContext(http.MethodPut, "/api/templates/deployment/1",
				templateBody(t, tc.content), gin.Params{{Key: "id", Value: "1"}})
			UpdateDeploymentTemplateHandler(c, svc)

			if w.Code != http.StatusBadRequest {
				t.Fatalf("HTTP = %d, want 400（HTTP 状态码与业务码一致）", w.Code)
			}
			got := decodeError(t, w)
			if got.Code != http.StatusBadRequest {
				t.Fatalf("业务 code = %d, want 400 (body=%s)", got.Code, w.Body.String())
			}
			if !strings.Contains(got.Message, tc.wantMessage) {
				t.Fatalf("message = %q, 应包含 %q", got.Message, tc.wantMessage)
			}
		})
	}
}
