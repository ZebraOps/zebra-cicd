package service

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/ZebraOps/ZebraCICD/internal/core"
	"github.com/ZebraOps/ZebraCICD/internal/model"
)

// TestVerifyImageInHarbor 覆盖"镜像是否真的推到 Harbor"的判定：
// 只有 tag 名单里出现目标 tag 才算成功。
func TestVerifyImageInHarbor(t *testing.T) {
	cases := []struct {
		name    string
		handler http.HandlerFunc
		tag     string
		want    bool
	}{
		{
			name: "tag 命中",
			handler: func(w http.ResponseWriter, r *http.Request) {
				fmt.Fprint(w, `[{"tags":[{"name":"20241104123045"},{"name":"latest"}]}]`)
			},
			tag:  "20241104123045",
			want: true,
		},
		{
			name: "tag 未命中",
			handler: func(w http.ResponseWriter, r *http.Request) {
				fmt.Fprint(w, `[{"tags":[{"name":"latest"}]}]`)
			},
			tag:  "20241104123045",
			want: false,
		},
		{
			name: "Harbor 返回空列表",
			handler: func(w http.ResponseWriter, r *http.Request) {
				fmt.Fprint(w, `[]`)
			},
			tag:  "20241104123045",
			want: false,
		},
		{
			name: "Harbor 返回非法 JSON",
			handler: func(w http.ResponseWriter, r *http.Request) {
				fmt.Fprint(w, `not-json`)
			},
			tag:  "20241104123045",
			want: false,
		},
		{
			// C7：401 现在会以带状态码的 error 暴露，不能再被当成「标签列表为空」静默吞掉。
			// 验证结果仍是 false（无法确认镜像存在），但错误必须能被上层看到。
			name: "Harbor 鉴权失败 401",
			handler: func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(http.StatusUnauthorized)
				fmt.Fprint(w, `{"errors":[{"code":"UNAUTHORIZED"}]}`)
			},
			tag:  "20241104123045",
			want: false,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(tc.handler)
			defer srv.Close()

			svc := &DeployService{harbor: core.NewHarborClient(srv.URL)}
			if got := svc.verifyImageInHarbor("zebra", "calc-api", tc.tag); got != tc.want {
				t.Fatalf("verifyImageInHarbor = %v, want %v", got, tc.want)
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
	got := svc.waitForJenkinsBuild(ctx, "app-job", 1)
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
