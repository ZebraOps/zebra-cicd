package service

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/ZebraOps/zebra-cicd/internal/core"
	"github.com/ZebraOps/zebra-cicd/internal/model"
)

// TestVerifyImageInHarbor 覆盖"镜像是否真的推到 Harbor"的判定：
// 只有 tag 名单里出现目标 tag 才算成功。
//
// C11：401/403/5xx/404 必须让 err 非 nil，且任务消息里要能看到上游状态码，
// 不能把「Harbor 查不了」折叠成「镜像未推送」。
func TestVerifyImageInHarbor(t *testing.T) {
	cases := []struct {
		name       string
		handler    http.HandlerFunc
		tag        string
		wantFound  bool
		wantErr    bool
		wantStatus string // 期望出现在错误与任务消息里的状态码
		wantMsg    string // 任务消息里必须出现的中文判定
	}{
		{
			name: "tag 命中",
			handler: func(w http.ResponseWriter, r *http.Request) {
				fmt.Fprint(w, `[{"tags":[{"name":"20241104123045"},{"name":"latest"}]}]`)
			},
			tag:       "20241104123045",
			wantFound: true,
		},
		{
			name: "tag 未命中",
			handler: func(w http.ResponseWriter, r *http.Request) {
				fmt.Fprint(w, `[{"tags":[{"name":"latest"}]}]`)
			},
			tag:       "20241104123045",
			wantFound: false,
		},
		{
			name: "Harbor 返回空列表",
			handler: func(w http.ResponseWriter, r *http.Request) {
				fmt.Fprint(w, `[]`)
			},
			tag:       "20241104123045",
			wantFound: false,
		},
		{
			// 响应体不是 JSON 属于「查不了」，同样必须以 err 暴露。
			name: "Harbor 返回非法 JSON",
			handler: func(w http.ResponseWriter, r *http.Request) {
				fmt.Fprint(w, `not-json`)
			},
			tag:       "20241104123045",
			wantFound: false,
			wantErr:   true,
		},
		{
			// C11：401 是「查不了 Harbor」，消息里要有 status=401 和鉴权提示，而不是「镜像未推送」。
			name: "Harbor 鉴权失败 401",
			handler: func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(http.StatusUnauthorized)
				fmt.Fprint(w, `{"errors":[{"code":"UNAUTHORIZED"}]}`)
			},
			tag:        "20241104123045",
			wantFound:  false,
			wantErr:    true,
			wantStatus: "status=401",
			wantMsg:    "鉴权失败或服务不可用",
		},
		{
			name: "Harbor 服务异常 500",
			handler: func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(http.StatusInternalServerError)
				fmt.Fprint(w, `internal error`)
			},
			tag:        "20241104123045",
			wantFound:  false,
			wantErr:    true,
			wantStatus: "status=500",
			wantMsg:    "鉴权失败或服务不可用",
		},
		{
			// 404 才是「镜像真没推」，消息仍然要带 404 方便确认。
			name: "Harbor 中不存在 404",
			handler: func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(http.StatusNotFound)
				fmt.Fprint(w, `{"errors":[{"code":"NOT_FOUND"}]}`)
			},
			tag:        "20241104123045",
			wantFound:  false,
			wantErr:    true,
			wantStatus: "status=404",
			wantMsg:    "镜像未推送",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(tc.handler)
			defer srv.Close()

			svc := &DeployService{harbor: core.NewHarborClient(srv.URL)}
			found, err := svc.verifyImageInHarbor("zebra", "calc-api", tc.tag)
			if found != tc.wantFound {
				t.Fatalf("found = %v, want %v", found, tc.wantFound)
			}
			if tc.wantErr {
				if err == nil {
					t.Fatal("期望返回 Harbor 查询错误，实际为 nil")
				}
				if !strings.Contains(err.Error(), tc.wantStatus) {
					t.Errorf("错误 = %q, 应包含 %q", err.Error(), tc.wantStatus)
				}
				msg := harborVerifyFailureMessage("zebra", "calc-api", tc.tag, err)
				if !strings.Contains(msg, tc.wantStatus) {
					t.Errorf("任务消息 = %q, 应包含上游状态 %q", msg, tc.wantStatus)
				}
				if !strings.Contains(msg, tc.wantMsg) {
					t.Errorf("任务消息 = %q, 应包含判定 %q", msg, tc.wantMsg)
				}
				return
			}
			if err != nil {
				t.Fatalf("期望 err = nil，实际 %v", err)
			}
		})
	}
}

// TestWaitForJenkinsBuild_Canceled 覆盖状态流转里的"取消即失败"：
// ctx 已取消时应立刻返回 false，不再轮询 Jenkins。
func TestWaitForJenkinsBuild_Canceled(t *testing.T) {
	svc := &DeployService{}

	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	start := time.Now()
	got := svc.waitForJenkinsBuild(ctx, 1, "app-job", 1)
	if got {
		t.Fatal("ctx 取消时应返回 false")
	}
	if elapsed := time.Since(start); elapsed > time.Second {
		t.Fatalf("取消后未立即返回，耗时 %v", elapsed)
	}
}

// TestDeployToK8s_NoDeploymentTemplate 覆盖部署阶段的前置闸门：
// 仓库没有部署模板时必须报明确业务错误，不能继续 apply 空 YAML。
func TestDeployToK8s_NoDeploymentTemplate(t *testing.T) {
	svc := &DeployService{db: newDryRunDB(t)}

	err := svc.deployToK8s(&model.DeployTask{ProjectID: 5, K8sClusterID: 2})
	if err == nil {
		t.Fatal("期望缺少部署模板的错误，实际为 nil")
	}
	const want = "no deployment template found for repo 5"
	if err.Error() != want {
		t.Fatalf("错误 = %q, want %q", err.Error(), want)
	}
}
