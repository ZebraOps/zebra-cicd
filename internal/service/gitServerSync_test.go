package service

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/ZebraOps/zebra-cicd/internal/model"
)

// 同步（整站拉项目）以前只允许 gitlab，现在四个平台都走 listRemoteRepos。
// 这里用桩站把 GitHub/Gitee 的真实响应形状摆出来，证明解析和认领字段是对的——
// 尤其是 Gitee：它的仓库对象里没有 clone_url，克隆地址只在 html_url 里。

func TestListRemoteRepos_GitHub_ArrayAndArchived(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer tk" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		if r.URL.Path != "/user/repos" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		_ = json.NewEncoder(w).Encode([]map[string]interface{}{
			{"id": 1, "name": "alpha", "full_name": "me/alpha", "clone_url": "https://github.com/me/alpha.git",
				"ssh_url": "git@github.com:me/alpha.git", "default_branch": "main", "language": "Go", "archived": false},
			{"id": 2, "name": "old", "full_name": "me/old", "clone_url": "https://github.com/me/old.git",
				"ssh_url": "git@github.com:me/old.git", "default_branch": "main", "language": "Go", "archived": true},
		})
	}))
	defer srv.Close()

	svc := &GitServerService{}
	repos, err := svc.listRemoteRepos(model.GitServer{Platform: "github", APIURL: srv.URL, Token: "tk"}, "", 1, 100)
	if err != nil {
		t.Fatalf("列项目失败: %v", err)
	}
	if len(repos) != 2 {
		t.Fatalf("条数 = %d, want 2", len(repos))
	}
	if repos[0].FullPath != "me/alpha" || repos[0].HTTPURL != "https://github.com/me/alpha.git" {
		t.Fatalf("第一条解析不对: %+v", repos[0])
	}
	if repos[1].Archived != true {
		t.Fatalf("归档标记没解析出来: %+v", repos[1])
	}
}

func TestListRemoteRepos_Gitee_HTMLURLFallback(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// apiBase 会给 gitee 补 /api/v5，桩站要把前缀吃掉
		if !strings.HasSuffix(r.URL.Path, "/user/repos") {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		if r.Header.Get("Authorization") != "token gt" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		_ = json.NewEncoder(w).Encode([]map[string]interface{}{
			{"id": 9, "name": "beta", "full_name": "me/beta", "path": "beta",
				"html_url": "https://gitee.com/me/beta.git", "ssh_url": "git@gitee.com:me/beta.git",
				"default_branch": "master", "language": "Python"},
		})
	}))
	defer srv.Close()

	svc := &GitServerService{}
	repos, err := svc.listRemoteRepos(model.GitServer{Platform: "gitee", APIURL: srv.URL, Token: "gt"}, "", 1, 100)
	if err != nil {
		t.Fatalf("列项目失败: %v", err)
	}
	if len(repos) != 1 {
		t.Fatalf("条数 = %d, want 1", len(repos))
	}
	// 没有 clone_url 时必须退回 html_url，否则同步进来的项目地址是空串
	if repos[0].HTTPURL != "https://gitee.com/me/beta.git" {
		t.Fatalf("HTTPURL = %q", repos[0].HTTPURL)
	}
	if repos[0].Path != "beta" || repos[0].DefaultBranch != "master" {
		t.Fatalf("解析不对: %+v", repos[0])
	}
}

func TestPlatformSyncable(t *testing.T) {
	for _, p := range []string{"gitlab", "github", "gitee", "gitea"} {
		if !platformSyncable(p) {
			t.Fatalf("%s 应支持同步", p)
		}
	}
	for _, p := range []string{"", "svn", "other"} {
		if platformSyncable(p) {
			t.Fatalf("%q 不该支持同步", p)
		}
	}
}
