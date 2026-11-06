package core

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// ---------- GitLab ----------

func TestGitLabGetBranches(t *testing.T) {
	t.Run("成功并转义项目路径", func(t *testing.T) {
		var gotEscapedPath, gotToken, gotMethod string
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			gotEscapedPath = r.URL.EscapedPath()
			gotToken = r.Header.Get("PRIVATE-TOKEN")
			gotMethod = r.Method
			w.WriteHeader(http.StatusOK)
			fmt.Fprint(w, `[{"name":"main"},{"name":"release/1.0"}]`)
		}))
		defer srv.Close()

		branches, err := NewGitLabClient(srv.URL, "tok-123").GetBranches("group/repo")
		if err != nil {
			t.Fatalf("期望成功，实际错误: %v", err)
		}
		// url.PathEscape("group/repo") == "group%2Frepo"，斜杠必须保持编码，否则 GitLab 会按两种路径解析
		const wantPath = "/api/v4/projects/group%2Frepo/repository/branches"
		if gotEscapedPath != wantPath {
			t.Errorf("请求路径 = %q, want %q", gotEscapedPath, wantPath)
		}
		if gotToken != "tok-123" {
			t.Errorf("PRIVATE-TOKEN = %q, want tok-123", gotToken)
		}
		if gotMethod != http.MethodGet {
			t.Errorf("method = %q, want GET", gotMethod)
		}
		if len(branches) != 2 || branches[0].Name != "main" || branches[1].Name != "release/1.0" {
			t.Fatalf("分支 = %+v", branches)
		}
	})

	t.Run("未配置 token 时不发 PRIVATE-TOKEN", func(t *testing.T) {
		var hasToken bool
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			hasToken = r.Header.Get("PRIVATE-TOKEN") != ""
			w.WriteHeader(http.StatusOK)
			fmt.Fprint(w, `[]`)
		}))
		defer srv.Close()

		if _, err := NewGitLabClient(srv.URL, "").GetBranches("1"); err != nil {
			t.Fatalf("期望成功，实际错误: %v", err)
		}
		if hasToken {
			t.Error("未配置 token 时不应携带 PRIVATE-TOKEN")
		}
	})

	t.Run("404 透传状态码与响应体", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusNotFound)
			fmt.Fprint(w, `{"message":"404 Project Not Found"}`)
		}))
		defer srv.Close()

		_, err := NewGitLabClient(srv.URL, "tok").GetBranches("group/missing")
		if err == nil {
			t.Fatal("期望错误，实际为 nil")
		}
		msg := err.Error()
		if !strings.Contains(msg, "gitlab API error: status=404") {
			t.Errorf("错误 = %q, 应包含 status=404", msg)
		}
		if !strings.Contains(msg, "404 Project Not Found") {
			t.Errorf("错误 = %q, 应包含响应体", msg)
		}
		if !strings.Contains(msg, "/api/v4/projects/group%2Fmissing/repository/branches") {
			t.Errorf("错误 = %q, 应包含请求 URL", msg)
		}
	})

	t.Run("响应不是 JSON 数组", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusOK)
			fmt.Fprint(w, `{"message":"ok"}`)
		}))
		defer srv.Close()

		_, err := NewGitLabClient(srv.URL, "tok").GetBranches("1")
		const wantPrefix = "failed to decode response: "
		if err == nil || !strings.HasPrefix(err.Error(), wantPrefix) {
			t.Fatalf("错误 = %v, want 前缀 %q", err, wantPrefix)
		}
	})
}

func TestGitLabGetProject(t *testing.T) {
	t.Run("成功解析项目地址", func(t *testing.T) {
		var gotEscapedPath string
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			gotEscapedPath = r.URL.EscapedPath()
			w.WriteHeader(http.StatusOK)
			fmt.Fprint(w, `{"path_with_namespace":"zebra/zebra-cicd","name":"zebra-cicd",`+
				`"ssh_url_to_repo":"git@gitlab:zebra/zebra-cicd.git",`+
				`"http_url_to_repo":"https://gitlab/zebra/zebra-cicd.git","description":"ci"}`)
		}))
		defer srv.Close()

		p, err := NewGitLabClient(srv.URL, "tok").GetProject("zebra/zebra-cicd")
		if err != nil {
			t.Fatalf("期望成功，实际错误: %v", err)
		}
		if gotEscapedPath != "/api/v4/projects/zebra%2Fzebra-cicd" {
			t.Errorf("请求路径 = %q", gotEscapedPath)
		}
		if p.Path != "zebra/zebra-cicd" || p.Name != "zebra-cicd" {
			t.Errorf("项目 = %+v", p)
		}
		if p.HTTPURLToRepo != "https://gitlab/zebra/zebra-cicd.git" {
			t.Errorf("HTTPURLToRepo = %q", p.HTTPURLToRepo)
		}
	})

	t.Run("403 错误", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusForbidden)
			fmt.Fprint(w, `{"message":"403 Forbidden"}`)
		}))
		defer srv.Close()

		_, err := NewGitLabClient(srv.URL, "tok").GetProject("1")
		if err == nil || !strings.Contains(err.Error(), "gitlab API error: status=403") {
			t.Fatalf("错误 = %v, want 包含 status=403", err)
		}
	})
}

func TestGitLabGetTags(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.EscapedPath() != "/api/v4/projects/9/repository/tags" {
			t.Errorf("请求路径 = %q", r.URL.EscapedPath())
		}
		w.WriteHeader(http.StatusOK)
		fmt.Fprint(w, `[{"name":"v1.0.0"},{"name":"v1.1.0"}]`)
	}))
	defer srv.Close()

	tags, err := NewGitLabClient(srv.URL, "tok").GetTags("9")
	if err != nil {
		t.Fatalf("期望成功，实际错误: %v", err)
	}
	if len(tags) != 2 || tags[0].Name != "v1.0.0" || tags[1].Name != "v1.1.0" {
		t.Fatalf("tags = %+v", tags)
	}
}

// ---------- Harbor ----------

func TestHarborGetImageTags(t *testing.T) {
	t.Run("扁平化多个 artifact 的 tag", func(t *testing.T) {
		var gotEscapedPath string
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			gotEscapedPath = r.URL.EscapedPath()
			w.WriteHeader(http.StatusOK)
			fmt.Fprint(w, `[{"tags":[{"name":"1.0"},{"name":"1.1"}]},{"tags":[{"name":"2.0"}]}]`)
		}))
		defer srv.Close()

		tags, err := NewHarborClient(srv.URL).GetImageTags("zebra", "calc-api")
		if err != nil {
			t.Fatalf("期望成功，实际错误: %v", err)
		}
		const wantPath = "/api/v2.0/projects/zebra/repositories/calc-api/artifacts"
		if gotEscapedPath != wantPath {
			t.Errorf("请求路径 = %q, want %q", gotEscapedPath, wantPath)
		}
		if len(tags) != 3 {
			t.Fatalf("tag 数 = %d, want 3 (%+v)", len(tags), tags)
		}
		want := []string{"1.0", "1.1", "2.0"}
		for i, name := range want {
			if tags[i].Name != name {
				t.Errorf("tags[%d] = %q, want %q", i, tags[i].Name, name)
			}
		}
	})

	t.Run("响应格式错误", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusOK)
			fmt.Fprint(w, `not-json`)
		}))
		defer srv.Close()

		if _, err := NewHarborClient(srv.URL).GetImageTags("zebra", "calc-api"); err == nil {
			t.Fatal("期望 json 解析错误，实际为 nil")
		}
	})

	t.Run("服务不可达", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
		url := srv.URL
		srv.Close() // 关闭后再请求，模拟 Harbor 不可达

		_, err := NewHarborClient(url).GetImageTags("zebra", "calc-api")
		if err == nil {
			t.Fatal("期望连接错误，实际为 nil")
		}
	})
}

// TestGitLabGetTags_HTTPStatusError 覆盖 C7：tag 接口必须校验状态码。
// 401/500 的响应体可能恰好能解码成空数组，原实现会返回 err=nil, tags=[]，
// 调用方于是把「鉴权失败」当成「仓库没有 tag」。
func TestGitLabGetTags_HTTPStatusError(t *testing.T) {
	cases := []struct {
		name    string
		status  int
		body    string
		wantErr string
	}{
		{"401 鉴权失败", http.StatusUnauthorized, `{"message":"401 Unauthorized"}`, "status=401"},
		{"500 服务异常", http.StatusInternalServerError, `{"message":"500 Internal Server Error"}`, "status=500"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(tc.status)
				fmt.Fprint(w, tc.body)
			}))
			defer srv.Close()

			tags, err := NewGitLabClient(srv.URL, "tok").GetTags("9")
			if err == nil {
				t.Fatalf("期望错误，实际为 nil（tags=%+v）", tags)
			}
			if tags != nil {
				t.Errorf("错误分支应返回 nil tags，实际 %+v", tags)
			}
			if !strings.Contains(err.Error(), tc.wantErr) {
				t.Errorf("错误 = %q, 应包含 %q", err.Error(), tc.wantErr)
			}
			if !strings.Contains(err.Error(), "/api/v4/projects/9/repository/tags") {
				t.Errorf("错误 = %q, 应包含请求 URL", err.Error())
			}
		})
	}
}

// TestHarborGetImageTags_HTTPStatusError 覆盖 C7：Harbor artifacts 接口必须校验状态码。
func TestHarborGetImageTags_HTTPStatusError(t *testing.T) {
	cases := []struct {
		name    string
		status  int
		body    string
		wantErr string
	}{
		{"401 鉴权失败", http.StatusUnauthorized, `{"errors":[{"code":"UNAUTHORIZED"}]}`, "status=401"},
		{"403 无权限", http.StatusForbidden, `{"errors":[{"code":"DENIED"}]}`, "status=403"},
		{"500 服务异常", http.StatusInternalServerError, `internal error`, "status=500"},
		// 404 必须是错误：原先会解码成空列表，被误报为「镜像未推送」
		{"404 仓库不存在", http.StatusNotFound, `{"errors":[{"code":"NOT_FOUND"}]}`, "status=404"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(tc.status)
				fmt.Fprint(w, tc.body)
			}))
			defer srv.Close()

			tags, err := NewHarborClient(srv.URL).GetImageTags("zebra", "calc-api")
			if err == nil {
				t.Fatalf("期望错误，实际为 nil（tags=%+v）", tags)
			}
			if tags != nil {
				t.Errorf("错误分支应返回 nil tags，实际 %+v", tags)
			}
			if !strings.Contains(err.Error(), tc.wantErr) {
				t.Errorf("错误 = %q, 应包含 %q", err.Error(), tc.wantErr)
			}
			if !strings.Contains(err.Error(), "/api/v2.0/projects/zebra/repositories/calc-api/artifacts") {
				t.Errorf("错误 = %q, 应包含请求 URL", err.Error())
			}
		})
	}
}

// TestGetImageTags_FallsBackToRegistryV2 覆盖「仓库不是 Harbor」的场景：
// 本地栈跑的是 registry:2，没有 /api/v2.0 API；没有这条退路时，
// 镜像明明推上去了也会被判成「未推送」，发布链路永远卡在验证阶段。
func TestGetImageTags_FallsBackToRegistryV2(t *testing.T) {
	var harborAsked, registryAsked bool

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v2.0/projects/zebraops/repositories/todo-service/artifacts":
			harborAsked = true
			w.WriteHeader(http.StatusNotFound)
			fmt.Fprint(w, `{"errors":[{"code":"NOT_FOUND"}]}`)
		case "/v2/zebraops/todo-service/tags/list":
			registryAsked = true
			fmt.Fprint(w, `{"name":"zebraops/todo-service","tags":["v1","20261106144013"]}`)
		default:
			t.Errorf("未预期请求: %s", r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	tags, err := NewHarborClient(srv.URL).GetImageTags("zebraops", "todo-service")
	if err != nil {
		t.Fatalf("应走 registry V2 退路成功，实际错误: %v", err)
	}
	if !harborAsked || !registryAsked {
		t.Fatalf("两次都应请求: harbor=%v registry=%v", harborAsked, registryAsked)
	}
	if len(tags) != 2 || tags[1].Name != "20261106144013" {
		t.Fatalf("tags = %+v", tags)
	}
}

// TestGetImageTagsRegistryV2_NotFound 确认退路也不通时仍然是「真失败」，
// 而不是静默返回空列表让上层误判成「镜像未推送」。
func TestGetImageTagsRegistryV2_NotFound(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNotFound)
	}))
	defer srv.Close()

	_, err := NewHarborClient(srv.URL).GetImageTags("zebraops", "nope")
	if err == nil {
		t.Fatal("两边都 404 时应返回错误")
	}
	if !IsHarborNotFound(err) {
		t.Errorf("应保留 404 语义，实际: %v", err)
	}
}

// TestNewHarborClient_NormalizesBaseURL 覆盖配置写法的容错：
// ZEBRA_APP_HARBORURL 常写成 zebra-registry:5000（无 scheme），
// 不补协议时 net/http 会把主机名当 scheme，报 unsupported protocol scheme。
func TestNewHarborClient_NormalizesBaseURL(t *testing.T) {
	var gotPath string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		fmt.Fprint(w, `{"tags":["v1"]}`)
	}))
	defer srv.Close()

	host := strings.TrimPrefix(srv.URL, "http://")
	if _, err := NewHarborClient(host).GetImageTagsViaRegistryAPI("p", "r"); err != nil {
		t.Fatalf("无 scheme 的地址应能用，实际: %v", err)
	}
	if gotPath != "/v2/p/r/tags/list" {
		t.Errorf("请求路径 = %q", gotPath)
	}
}
