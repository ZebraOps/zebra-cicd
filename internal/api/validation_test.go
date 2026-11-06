package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
)

func init() {
	gin.SetMode(gin.TestMode)
}

// newGinContext 构造一个可直接调用 handler 的 gin 上下文。
func newGinContext(method, target, body string, params gin.Params) (*gin.Context, *httptest.ResponseRecorder) {
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	req := httptest.NewRequest(method, target, strings.NewReader(body))
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	c.Request = req
	c.Params = params
	return c, w
}

type apiError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
	Error   string `json:"error"`
}

func decodeError(t *testing.T, w *httptest.ResponseRecorder) apiError {
	t.Helper()
	var got apiError
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
		t.Fatalf("响应不是合法 JSON: %q, err=%v", w.Body.String(), err)
	}
	return got
}

// TestCreateDeployTaskHandler_Validation 覆盖创建部署任务的必填校验顺序。
// 校验全部发生在 svc 调用之前，因此 svc 传 nil 即可，不触碰数据库。
func TestCreateDeployTaskHandler_Validation(t *testing.T) {
	cases := []struct {
		name        string
		body        string
		wantHTTP    int
		wantMessage string
		msgContains bool
	}{
		{
			name:        "请求体不是合法 JSON",
			body:        `{"project_id":"abc"}`,
			wantHTTP:    http.StatusBadRequest,
			wantMessage: "json: cannot unmarshal string into Go struct field",
			msgContains: true,
		},
		{
			name:        "缺少 ProjectID/EnvID",
			body:        `{}`,
			wantHTTP:    http.StatusBadRequest,
			wantMessage: "ProjectID and EnvID are required",
		},
		{
			name:        "只有 ProjectID 仍缺 EnvID",
			body:        `{"project_id":1}`,
			wantHTTP:    http.StatusBadRequest,
			wantMessage: "ProjectID and EnvID are required",
		},
		{
			name:        "缺少 K8sClusterID",
			body:        `{"project_id":1,"env_id":2}`,
			wantHTTP:    http.StatusBadRequest,
			wantMessage: "K8sClusterID is required",
		},
		{
			name:        "缺少 JenkinsJobName",
			body:        `{"project_id":1,"env_id":2,"k8s_cluster_id":3}`,
			wantHTTP:    http.StatusBadRequest,
			wantMessage: "JenkinsJobName is required",
		},
		{
			name:        "缺少 HarborProject",
			body:        `{"project_id":1,"env_id":2,"k8s_cluster_id":3,"jenkins_job_name":"job"}`,
			wantHTTP:    http.StatusBadRequest,
			wantMessage: "HarborProject and ImageName are required",
		},
		{
			name:        "缺少 ImageName",
			body:        `{"project_id":1,"env_id":2,"k8s_cluster_id":3,"jenkins_job_name":"job","harbor_project":"zebra"}`,
			wantHTTP:    http.StatusBadRequest,
			wantMessage: "HarborProject and ImageName are required",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c, w := newGinContext(http.MethodPost, "/api/deploys", tc.body, nil)
			createDeployTaskHandler(c, nil)

			// 统一信封：HTTP 恒 200，业务错误码在 body 的 code 里。
			// （裸 JSON + HTTP 400 会让前端 axios 拦截器拿不到错误文案）
			if w.Code != http.StatusOK {
				t.Fatalf("HTTP = %d, want 200（业务错误走信封）body=%s", w.Code, w.Body.String())
			}
			got := decodeError(t, w)
			if got.Code != http.StatusBadRequest {
				t.Fatalf("业务 code = %d, want 400 (body=%s)", got.Code, w.Body.String())
			}
			if tc.msgContains {
				if !strings.Contains(got.Message, tc.wantMessage) {
					t.Fatalf("message = %q, 期望包含 %q", got.Message, tc.wantMessage)
				}
				return
			}
			if got.Message != tc.wantMessage {
				t.Fatalf("message = %q, want %q", got.Message, tc.wantMessage)
			}
		})
	}
}

func TestGetDeployTaskHandler_InvalidID(t *testing.T) {
	cases := []struct {
		name string
		id   string
	}{
		{"非数字", "abc"},
		{"空 id", ""},
		{"带小数", "1.5"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c, w := newGinContext(http.MethodGet, "/api/deploys/x", "", gin.Params{{Key: "id", Value: tc.id}})
			getDeployTaskHandler(c, nil)

			if w.Code != http.StatusOK {
				t.Fatalf("HTTP = %d, want 200（业务错误走信封）", w.Code)
			}
			got := decodeError(t, w)
			if got.Code != http.StatusBadRequest {
				t.Fatalf("业务 code = %d, want 400", got.Code)
			}
			if got.Message != "invalid id format" {
				t.Fatalf("message = %q, want invalid id format", got.Message)
			}
		})
	}
}

// TestDeletePodHandler_Validation 覆盖 k8s 操作的前置校验：cluster id 与 pod 名。
func TestDeletePodHandler_Validation(t *testing.T) {
	cases := []struct {
		name        string
		params      gin.Params
		wantMessage string
	}{
		{
			name:        "cluster id 非法",
			params:      gin.Params{{Key: "id", Value: "abc"}, {Key: "name", Value: "calc-api-0"}},
			wantMessage: "invalid id format",
		},
		{
			name:        "pod 名为空",
			params:      gin.Params{{Key: "id", Value: "1"}},
			wantMessage: "pod name is required",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c, w := newGinContext(http.MethodDelete, "/api/k8s/clusters/1/pods/default/x", "", tc.params)
			DeletePodHandler(c, nil)

			// types.Error 统一返回 HTTP 200 + 业务 code，这里断言该契约。
			if w.Code != http.StatusOK {
				t.Fatalf("HTTP = %d, want 200", w.Code)
			}
			got := decodeError(t, w)
			if got.Code != http.StatusBadRequest {
				t.Fatalf("业务 code = %d, want 400", got.Code)
			}
			if got.Message != tc.wantMessage {
				t.Fatalf("message = %q, want %q", got.Message, tc.wantMessage)
			}
		})
	}
}

// TestRestartDeploymentHandler_Validation 覆盖 deployment 名的前置校验。
func TestRestartDeploymentHandler_Validation(t *testing.T) {
	cases := []struct {
		name        string
		params      gin.Params
		wantMessage string
	}{
		{
			name:        "cluster id 非法",
			params:      gin.Params{{Key: "id", Value: "x"}, {Key: "name", Value: "calc-api"}},
			wantMessage: "invalid id format",
		},
		{
			name:        "deployment 名为空",
			params:      gin.Params{{Key: "id", Value: "1"}},
			wantMessage: "deployment name is required",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c, w := newGinContext(http.MethodPost, "/api/k8s/clusters/1/deployments/x/restart", "", tc.params)
			RestartDeploymentHandler(c, nil)

			if w.Code != http.StatusOK {
				t.Fatalf("HTTP = %d, want 200", w.Code)
			}
			got := decodeError(t, w)
			if got.Code != http.StatusBadRequest || got.Message != tc.wantMessage {
				t.Fatalf("body = %+v, want code=400 message=%q", got, tc.wantMessage)
			}
		})
	}
}

func TestGetClusterByIDHandler_InvalidID(t *testing.T) {
	c, w := newGinContext(http.MethodGet, "/api/k8s/clusters/x", "", gin.Params{{Key: "id", Value: "abc"}})
	GetClusterByIDHandler(c, nil)

	if w.Code != http.StatusOK {
		t.Fatalf("HTTP = %d, want 200", w.Code)
	}
	got := decodeError(t, w)
	if got.Code != http.StatusBadRequest || got.Message != "invalid id format" {
		t.Fatalf("body = %+v", got)
	}
}

// TestGetDeploymentHandler_Validation 覆盖 C6：deployment 名与 cluster id 的前置校验。
// 校验发生在 svc 调用之前，svc 传 nil 即可。
func TestGetDeploymentHandler_Validation(t *testing.T) {
	cases := []struct {
		name        string
		params      gin.Params
		wantMessage string
	}{
		{
			name:        "cluster id 非法",
			params:      gin.Params{{Key: "id", Value: "abc"}, {Key: "name", Value: "calc-api"}},
			wantMessage: "invalid id format",
		},
		{
			name:        "deployment 名为空",
			params:      gin.Params{{Key: "id", Value: "1"}},
			wantMessage: "deployment name is required",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c, w := newGinContext(http.MethodGet, "/api/k8s/clusters/1/deployments/x", "", tc.params)
			GetDeploymentHandler(c, nil)

			if w.Code != http.StatusOK {
				t.Fatalf("HTTP = %d, want 200", w.Code)
			}
			got := decodeError(t, w)
			if got.Code != http.StatusBadRequest || got.Message != tc.wantMessage {
				t.Fatalf("body = %+v, want code=400 message=%q", got, tc.wantMessage)
			}
		})
	}
}
