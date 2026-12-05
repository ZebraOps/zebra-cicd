package service

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/ZebraOps/zebra-cicd/internal/model"
)

func TestNormalizeGitServer_Defaults(t *testing.T) {
	g := &model.GitServer{Name: "  github  ", Platform: "GitHub"}
	if err := normalizeGitServer(g); err != nil {
		t.Fatalf("不该报错: %v", err)
	}
	if g.Name != "github" {
		t.Fatalf("名称应去掉空格: %q", g.Name)
	}
	if g.Platform != "github" {
		t.Fatalf("平台应小写: %q", g.Platform)
	}
	if g.APIURL != "https://api.github.com" {
		t.Fatalf("GitHub 空地址应补默认: %q", g.APIURL)
	}
	if g.DeployType != "cloud" || g.DefaultBranch != "main" || g.Status != "active" {
		t.Fatalf("默认值不对: %+v", g)
	}
}

func TestNormalizeGitServer_Validations(t *testing.T) {
	cases := []struct {
		name string
		in   model.GitServer
		want string
	}{
		{"无名称", model.GitServer{Platform: "gitlab", APIURL: "https://g.example.com"}, "名称必填"},
		{"无平台", model.GitServer{Name: "x"}, "平台类型必填"},
		{"自建无地址", model.GitServer{Name: "x", Platform: "gitlab"}, "API 地址必填"},
		{"部署形态非法", model.GitServer{Name: "x", Platform: "gitlab", APIURL: "https://g", DeployType: "私网"}, "local 或 cloud"},
	}
	for _, c := range cases {
		in := c.in
		err := normalizeGitServer(&in)
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Fatalf("%s: 期望错误含 %q，实际 %v", c.name, c.want, err)
		}
	}
}

func TestProbeEndpoint(t *testing.T) {
	cases := []struct {
		name, url, headerKey, headerVal string
		g                               model.GitServer
	}{
		{"gitlab 根域名", "https://gitlab.example.com/api/v4/user", "PRIVATE-TOKEN", "tk",
			model.GitServer{Platform: "gitlab", APIURL: "https://gitlab.example.com", Token: "tk"}},
		{"gitlab 已带 api/v4", "https://gitlab.example.com/api/v4/user", "PRIVATE-TOKEN", "tk2",
			model.GitServer{Platform: "gitlab", APIURL: "https://gitlab.example.com/api/v4", Token: "tk2"}},
		{"github", "https://api.github.com/user", "Authorization", "Bearer gh",
			model.GitServer{Platform: "github", APIURL: "https://api.github.com", Token: "gh"}},
	}
	for _, c := range cases {
		u, hdr := probeEndpoint(c.g)
		if u != c.url {
			t.Fatalf("%s: url = %q, want %q", c.name, u, c.url)
		}
		if hdr[c.headerKey] != c.headerVal {
			t.Fatalf("%s: header %s = %q, want %q", c.name, c.headerKey, hdr[c.headerKey], c.headerVal)
		}
	}

	// gitee 的令牌走 query
	u, _ := probeEndpoint(model.GitServer{Platform: "gitee", Token: "gt"})
	if !strings.Contains(u, "access_token=gt") {
		t.Fatalf("gitee url = %q", u)
	}

	// 未知平台
	if u, _ := probeEndpoint(model.GitServer{Platform: "svn"}); u != "" {
		t.Fatalf("未知平台应返回空地址，实际 %q", u)
	}
}

// 用本地 httptest 冒充 GitLab：200 + username 应判为通过
func TestProbeGitServer_OK(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("PRIVATE-TOKEN") != "good" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]interface{}{"username": "chenwenming"})
	}))
	defer srv.Close()

	res := probeGitServer(model.GitServer{Platform: "gitlab", APIURL: srv.URL, Token: "good"})
	if !res.OK {
		t.Fatalf("应通过，实际: %+v", res)
	}
	if res.Account != "chenwenming" {
		t.Fatalf("账号 = %q", res.Account)
	}
}

func TestProbeGitServer_BadToken(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
	}))
	defer srv.Close()

	res := probeGitServer(model.GitServer{Platform: "gitlab", APIURL: srv.URL, Token: "bad"})
	if res.OK {
		t.Fatalf("401 不该判为通过")
	}
	if !strings.Contains(res.Message, "认证失败") {
		t.Fatalf("说明应指出认证失败: %q", res.Message)
	}
}

func TestProbeGitServer_ServerError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadGateway)
		_, _ = w.Write([]byte("upstream down"))
	}))
	defer srv.Close()

	res := probeGitServer(model.GitServer{Platform: "gitlab", APIURL: srv.URL, Token: "x"})
	if res.OK || !strings.Contains(res.Message, "502") {
		t.Fatalf("应报 502，实际: %+v", res)
	}
}

func TestHumanizeGitError(t *testing.T) {
	cases := map[string]string{
		"dial tcp: lookup git.example.com: no such host":     "域名解析失败",
		"dial tcp 10.0.0.1:443: connect: connection refused": "连接被拒绝",
		"context deadline exceeded":                          "请求超时",
		"x509: certificate signed by unknown authority":      "证书校验失败",
	}
	for in, want := range cases {
		got := humanizeGitError(assertErr(in))
		if !strings.Contains(got, want) {
			t.Fatalf("%q → %q, 期望含 %q", in, got, want)
		}
	}
}

type strErr string

func (s strErr) Error() string { return string(s) }

func assertErr(s string) error { return strErr(s) }
