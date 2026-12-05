package service

import (
	"encoding/json"
	"fmt"
	"net/url"
	"strings"

	"github.com/ZebraOps/zebra-cicd/internal/model"
)

// 多平台浏览：GitLab / GitHub / Gitee / Gitea。
// 统一成 remoteRepo，上层（同步、导入、选分支）不再关心平台差异。
//
// 用项目「完整路径」而不是数字 ID 做标识：GitHub/Gitee 的分支接口只认 owner/repo，
// 只有 GitLab 能用数字 ID。路径对三者都通用。

type remoteRepo struct {
	ID            int
	Name          string
	Path          string
	FullPath      string
	Description   string
	HTTPURL       string
	SSHURL        string
	DefaultBranch string
	Language      string
	Archived      bool
}

// RemoteProject 对外返回的项目（导入选择用）
type RemoteProject struct {
	ExternalID    int    `json:"external_id"`
	FullPath      string `json:"full_path"`
	Name          string `json:"name"`
	Path          string `json:"path"`
	Description   string `json:"description"`
	HTTPURL       string `json:"http_url"`
	DefaultBranch string `json:"default_branch"`
	Imported      bool   `json:"imported"`
}

// GitRef 分支或标签
type GitRef struct {
	Name    string `json:"name"`
	Default bool   `json:"default"`
	Commit  string `json:"commit,omitempty"`
}

// apiBase 各平台的接口根地址
func apiBase(g model.GitServer) string {
	base := strings.TrimRight(g.APIURL, "/")
	switch g.Platform {
	case "gitlab":
		if !strings.Contains(base, "/api/") {
			base += "/api/v4"
		}
	case "gitea":
		if !strings.Contains(base, "/api/") {
			base += "/api/v1"
		}
	case "github":
		if base == "" {
			base = "https://api.github.com"
		}
	case "gitee":
		// 只有官方站点或留空才补官方路径：Gitee 企业版/自建实例的域名不能写死
		if base == "" || base == "https://gitee.com" {
			base = "https://gitee.com/api/v5"
		} else if !strings.Contains(base, "/api/") {
			base += "/api/v5"
		}
	}
	return base
}

// authHeaders 认证头（各平台写法不同）
func authHeaders(g model.GitServer) map[string]string {
	tok := strings.TrimSpace(g.Token)
	switch g.Platform {
	case "gitlab":
		return map[string]string{"PRIVATE-TOKEN": tok}
	case "gitea":
		return map[string]string{"Authorization": "token " + tok}
	case "gitee":
		return map[string]string{"Authorization": "token " + tok}
	default:
		return map[string]string{"Authorization": "Bearer " + tok, "Accept": "application/vnd.github+json"}
	}
}

// gitGet 带令牌 GET（错误已翻人话）
func gitGet(g model.GitServer, path string, query map[string]string) ([]byte, error) {
	u := apiBase(g) + path
	if len(query) > 0 {
		q := url.Values{}
		for k, v := range query {
			if v != "" {
				q.Set(k, v)
			}
		}
		if enc := q.Encode(); enc != "" {
			u += "?" + enc
		}
	}
	req, err := newGitRequest(g, u)
	if err != nil {
		return nil, err
	}
	return doGitRequest(req)
}

type githubRepo struct {
	ID            int    `json:"id"`
	Name          string `json:"name"`
	FullName      string `json:"full_name"`
	Description   string `json:"description"`
	CloneURL      string `json:"clone_url"`
	SSHURL        string `json:"ssh_url"`
	DefaultBranch string `json:"default_branch"`
	Language      string `json:"language"`
	Archived      bool   `json:"archived"`
}

// giteeRepo 注意：Gitee 的仓库对象里**没有** clone_url / archived，
// 克隆地址只有 html_url（已带 .git）和 ssh_url。少写这条会让同步进来的项目地址全是空串。
type giteeRepo struct {
	ID            int    `json:"id"`
	Name          string `json:"name"`
	FullName      string `json:"full_name"`
	Path          string `json:"path"`
	Description   string `json:"description"`
	HTMLURL       string `json:"html_url"`
	CloneURL      string `json:"clone_url"`
	SSHURL        string `json:"ssh_url"`
	DefaultBranch string `json:"default_branch"`
	Language      string `json:"language"`
}

func convertGitHubRepos(in []githubRepo) []remoteRepo {
	out := make([]remoteRepo, 0, len(in))
	for _, r := range in {
		out = append(out, remoteRepo{
			ID: r.ID, Name: r.Name, Path: r.Name, FullPath: r.FullName,
			Description: r.Description, HTTPURL: r.CloneURL, SSHURL: r.SSHURL,
			DefaultBranch: r.DefaultBranch, Language: r.Language, Archived: r.Archived,
		})
	}
	return out
}

func convertGiteeRepos(in []giteeRepo) []remoteRepo {
	out := make([]remoteRepo, 0, len(in))
	for _, r := range in {
		p := r.Path
		if p == "" {
			p = r.Name
		}
		httpURL := r.CloneURL
		if httpURL == "" {
			httpURL = r.HTMLURL
		}
		out = append(out, remoteRepo{
			ID: r.ID, Name: r.Name, Path: p, FullPath: r.FullName,
			Description: r.Description, HTTPURL: httpURL, SSHURL: r.SSHURL,
			DefaultBranch: r.DefaultBranch, Language: r.Language,
		})
	}
	return out
}

// listRemoteRepos 列站点里的项目（分页 + 搜索）
func (s *GitServerService) listRemoteRepos(g model.GitServer, search string, page, size int) ([]remoteRepo, error) {
	if page <= 0 {
		page = 1
	}
	if size <= 0 || size > 100 {
		size = 10
	}
	// membership=true 很关键：GitLab 不加这个会返回全站公开项目（实测混进一堆陌生仓库）
	q := map[string]string{"per_page": fmt.Sprint(size), "page": fmt.Sprint(page), "search": search, "membership": "true"}

	switch g.Platform {
	case "gitlab", "gitea":
		body, err := gitGet(g, "/projects", q)
		if err != nil {
			return nil, err
		}
		var raw []struct {
			ID                int    `json:"id"`
			Name              string `json:"name"`
			Path              string `json:"path"`
			PathWithNamespace string `json:"path_with_namespace"`
			Description       string `json:"description"`
			HTTPURLToRepo     string `json:"http_url_to_repo"`
			SSHURLToRepo      string `json:"ssh_url_to_repo"`
			DefaultBranch     string `json:"default_branch"`
			Archived          bool   `json:"archived"`
		}
		if err := json.Unmarshal(body, &raw); err != nil {
			return nil, fmt.Errorf("解析项目列表失败: %v", err)
		}
		out := make([]remoteRepo, 0, len(raw))
		for _, p := range raw {
			out = append(out, remoteRepo{
				ID: p.ID, Name: p.Name, Path: p.Path, FullPath: p.PathWithNamespace,
				Description: p.Description, HTTPURL: p.HTTPURLToRepo, SSHURL: p.SSHURLToRepo,
				DefaultBranch: p.DefaultBranch, Archived: p.Archived,
			})
		}
		return out, nil

	case "github":
		path := "/user/repos"
		qq := map[string]string{"per_page": fmt.Sprint(size), "page": fmt.Sprint(page), "sort": "updated"}
		if search != "" {
			path = "/search/repositories"
			qq = map[string]string{"q": search, "per_page": fmt.Sprint(size), "page": fmt.Sprint(page)}
		}
		body, err := gitGet(g, path, qq)
		if err != nil {
			return nil, err
		}
		var payload struct {
			Items []githubRepo `json:"items"`
		}
		if err := json.Unmarshal(body, &payload); err == nil && payload.Items != nil {
			return convertGitHubRepos(payload.Items), nil
		}
		var list []githubRepo
		if err := json.Unmarshal(body, &list); err != nil {
			return nil, fmt.Errorf("解析 GitHub 项目列表失败: %v", err)
		}
		return convertGitHubRepos(list), nil

	case "gitee":
		path := "/user/repos"
		qq := map[string]string{"per_page": fmt.Sprint(size), "page": fmt.Sprint(page), "sort": "updated"}
		if search != "" {
			path = "/search/repositories"
			qq = map[string]string{"q": search, "per_page": fmt.Sprint(size), "page": fmt.Sprint(page)}
		}
		body, err := gitGet(g, path, qq)
		if err != nil {
			return nil, err
		}
		var raw []giteeRepo
		if err := json.Unmarshal(body, &raw); err != nil {
			return nil, fmt.Errorf("解析 Gitee 项目列表失败: %v", err)
		}
		return convertGiteeRepos(raw), nil
	}
	return nil, fmt.Errorf("暂不支持浏览平台 %q（支持 gitlab / github / gitee / gitea）", g.Platform)
}

// listRefsByPath 列分支或标签（按项目完整路径，三平台通用）
func (s *GitServerService) listRefsByPath(g model.GitServer, projectPath, kind, search string) ([]GitRef, error) {
	if strings.TrimSpace(projectPath) == "" {
		return nil, fmt.Errorf("缺少项目路径")
	}
	if kind == "" {
		kind = "branch"
	}
	resource := "branches"
	if kind == "tag" {
		resource = "tags"
	}

	var path string
	switch g.Platform {
	case "gitlab", "gitea":
		path = fmt.Sprintf("/projects/%s/repository/%s", url.PathEscape(projectPath), resource)
	case "github", "gitee":
		path = fmt.Sprintf("/repos/%s/%s", projectPath, resource)
	default:
		return nil, fmt.Errorf("暂不支持平台 %q", g.Platform)
	}

	// search 只有 GitLab/Gitea 原生支持；其它平台拉回来本地筛
	q := map[string]string{"per_page": "100"}
	if search != "" && (g.Platform == "gitlab" || g.Platform == "gitea") {
		q["search"] = search
	}

	body, err := gitGet(g, path, q)
	if err != nil {
		return nil, err
	}

	var raw []struct {
		Name    string `json:"name"`
		Default bool   `json:"default"`
		Commit  struct {
			ID  string `json:"id"`
			Sha string `json:"sha"`
		} `json:"commit"`
	}
	if err := json.Unmarshal(body, &raw); err != nil {
		return nil, fmt.Errorf("解析%s失败: %v", resource, err)
	}

	needle := strings.ToLower(strings.TrimSpace(search))
	out := make([]GitRef, 0, len(raw))
	for _, r := range raw {
		if needle != "" && !strings.Contains(strings.ToLower(r.Name), needle) {
			continue
		}
		sha := r.Commit.ID
		if sha == "" {
			sha = r.Commit.Sha
		}
		out = append(out, GitRef{Name: r.Name, Default: r.Default, Commit: shortSHA(sha)})
	}
	return out, nil
}

// getRemoteRepo 取单个项目详情（导入时用）
func (s *GitServerService) getRemoteRepo(g model.GitServer, projectPath string) (*remoteRepo, error) {
	var path string
	switch g.Platform {
	case "gitlab", "gitea":
		path = "/projects/" + url.PathEscape(projectPath)
	case "github", "gitee":
		path = "/repos/" + projectPath
	default:
		return nil, fmt.Errorf("暂不支持平台 %q", g.Platform)
	}
	body, err := gitGet(g, path, nil)
	if err != nil {
		return nil, err
	}

	switch g.Platform {
	case "github":
		var r githubRepo
		if err := json.Unmarshal(body, &r); err != nil {
			return nil, err
		}
		list := convertGitHubRepos([]githubRepo{r})
		return &list[0], nil
	case "gitee":
		var r giteeRepo
		if err := json.Unmarshal(body, &r); err != nil {
			return nil, err
		}
		list := convertGiteeRepos([]giteeRepo{r})
		return &list[0], nil
	}

	var p struct {
		ID                int    `json:"id"`
		Name              string `json:"name"`
		Path              string `json:"path"`
		PathWithNamespace string `json:"path_with_namespace"`
		Description       string `json:"description"`
		HTTPURLToRepo     string `json:"http_url_to_repo"`
		SSHURLToRepo      string `json:"ssh_url_to_repo"`
		DefaultBranch     string `json:"default_branch"`
		Archived          bool   `json:"archived"`
	}
	if err := json.Unmarshal(body, &p); err != nil {
		return nil, err
	}
	return &remoteRepo{
		ID: p.ID, Name: p.Name, Path: p.Path, FullPath: p.PathWithNamespace,
		Description: p.Description, HTTPURL: p.HTTPURLToRepo, SSHURL: p.SSHURLToRepo,
		DefaultBranch: p.DefaultBranch, Archived: p.Archived,
	}, nil
}

// ListProjects 对外：站点项目分页搜索（带 imported 标记）
func (s *GitServerService) ListProjects(id uint, search string, page, size int) ([]RemoteProject, int, error) {
	g, err := s.Get(id)
	if err != nil {
		return nil, 0, err
	}
	repos, err := s.listRemoteRepos(*g, search, page, size)
	if err != nil {
		return nil, 0, err
	}

	var imported []string
	s.db.Model(&model.Repo{}).Where("git_server_id = ?", g.ID).Pluck("external_path", &imported)
	importedSet := make(map[string]bool, len(imported))
	for _, v := range imported {
		importedSet[v] = true
	}

	out := make([]RemoteProject, 0, len(repos))
	for _, r := range repos {
		out = append(out, RemoteProject{
			ExternalID: r.ID, FullPath: r.FullPath, Name: r.Name, Path: r.Path,
			Description: r.Description, HTTPURL: r.HTTPURL, DefaultBranch: r.DefaultBranch,
			Imported: importedSet[r.FullPath],
		})
	}
	return out, len(out), nil
}

// ListRefs 对外：按项目路径列分支/标签（支持关键字搜索）
func (s *GitServerService) ListRefs(id uint, projectPath, kind, search string) ([]GitRef, error) {
	g, err := s.Get(id)
	if err != nil {
		return nil, err
	}
	return s.listRefsByPath(*g, projectPath, kind, search)
}

// ImportProjects 按项目路径导入（已存在的按 external_path 更新元信息）
func (s *GitServerService) ImportProjects(id uint, projectPaths []string) (*SyncReposResult, error) {
	g, err := s.Get(id)
	if err != nil {
		return nil, err
	}
	if len(projectPaths) == 0 {
		return nil, fmt.Errorf("没有选择项目")
	}
	res := &SyncReposResult{}
	for _, p := range projectPaths {
		detail, err := s.getRemoteRepo(*g, p)
		if err != nil {
			res.Skipped++
			res.Details = append(res.Details, fmt.Sprintf("%s: %v", p, err))
			continue
		}
		res.Fetched++
		created, err := s.upsertRepo(*g, *detail)
		if err != nil {
			res.Skipped++
			res.Details = append(res.Details, fmt.Sprintf("%s: %v", p, err))
			continue
		}
		if created {
			res.Created++
		} else {
			res.Updated++
		}
	}
	return res, nil
}

func shortSHA(s string) string {
	if len(s) > 8 {
		return s[:8]
	}
	return s
}

// ProjectDetail 新建仓库时的"选一个项目就带出字段"用
type ProjectDetail struct {
	FullPath      string `json:"full_path"`
	Name          string `json:"name"`
	EName         string `json:"e_name"`
	HTTPURL       string `json:"http_url"`
	SSHURL        string `json:"ssh_url"`
	Description   string `json:"description"`
	DefaultBranch string `json:"default_branch"`
	Language      string `json:"language"`
	ExternalID    int    `json:"external_id"`
}

// GetProjectDetail 取单个项目详情，顺便给出新建仓库要填的默认值
func (s *GitServerService) GetProjectDetail(id uint, path string) (*ProjectDetail, error) {
	g, err := s.Get(id)
	if err != nil {
		return nil, err
	}
	r, err := s.getRemoteRepo(*g, path)
	if err != nil {
		return nil, err
	}
	lang := normalizeLanguage(r.Language)
	if lang == "" && (g.Platform == "gitlab" || g.Platform == "gitea") {
		lang = normalizeLanguage(fetchProjectLanguage(*g, *r))
	}
	return &ProjectDetail{
		FullPath: r.FullPath, Name: r.Name, EName: r.Path,
		HTTPURL: r.HTTPURL, SSHURL: r.SSHURL, Description: r.Description,
		DefaultBranch: r.DefaultBranch, Language: lang, ExternalID: r.ID,
	}, nil
}
