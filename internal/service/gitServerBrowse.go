package service

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/ZebraOps/ZebraCICD/internal/model"
)

// Git 站点的「浏览」能力：给「构建任务」选分支/标签、给「项目管理」挑仓库用。
// 这些接口都是即时查询，不落库——落库的是选好之后建出来的 Repo。

// RemoteProject 站点里的一个项目（用于导入选择）
type RemoteProject struct {
	ExternalID    int    `json:"external_id"`
	Name          string `json:"name"`
	Path          string `json:"path"`
	FullPath      string `json:"full_path"`
	Description   string `json:"description"`
	HTTPURL       string `json:"http_url"`
	DefaultBranch string `json:"default_branch"`
	Language      string `json:"language,omitempty"`
	Imported      bool   `json:"imported"` // 本地项目列表里是否已有（按 external_id 认领）
}

// GitRef 分支或标签
type GitRef struct {
	Name    string `json:"name"`
	Default bool   `json:"default"`
	Commit  string `json:"commit,omitempty"`
}

// gitGet 统一发一次带令牌的 GET，返回 body；错误已经翻成人话
func gitGet(g model.GitServer, path string, query map[string]string) ([]byte, error) {
	base := strings.TrimRight(g.APIURL, "/")
	if !strings.Contains(base, "/api/") {
		base += "/api/v4"
	}
	url := base + path + "?"
	first := true
	for k, v := range query {
		if !first {
			url += "&"
		}
		url += k + "=" + v
		first = false
	}
	url = strings.TrimSuffix(url, "?")

	req, err := http.NewRequest(http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("PRIVATE-TOKEN", strings.TrimSpace(g.Token))

	client := &http.Client{Timeout: 20 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("%s", humanizeGitError(err))
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 8<<20))

	if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
		return nil, fmt.Errorf("认证失败（%d）：令牌无效或权限不足", resp.StatusCode)
	}
	if resp.StatusCode == http.StatusNotFound {
		return nil, fmt.Errorf("接口不存在（404）：地址或项目 ID 不对")
	}
	if resp.StatusCode >= 300 {
		return nil, fmt.Errorf("GitLab 返回 %d：%s", resp.StatusCode, snippet(body))
	}
	return body, nil
}

// ListProjects 列出站点里的项目；search 为空时按最近活动倒序
func (s *GitServerService) ListProjects(id uint, search string, page, size int) ([]RemoteProject, int, error) {
	g, err := s.Get(id)
	if err != nil {
		return nil, 0, err
	}
	if g.Platform != "gitlab" {
		return nil, 0, fmt.Errorf("目前只支持 GitLab 站点浏览项目")
	}
	if page <= 0 {
		page = 1
	}
	if size <= 0 || size > 100 {
		size = 10
	}

	var raw []gitlabProject
	body, err := gitGet(*g, "/projects", map[string]string{
		"membership": "true",
		"per_page":   fmt.Sprint(size),
		"page":       fmt.Sprint(page),
		"order_by":   "last_activity_at",
		"simple":     "true",
		"search":     search,
	})
	if err != nil {
		return nil, 0, err
	}
	if err := json.Unmarshal(body, &raw); err != nil {
		return nil, 0, fmt.Errorf("解析项目列表失败: %v", err)
	}

	// 已导入的标记：一次查出该站点下所有 external_id
	var importedIDs []int
	s.db.Model(&model.Repo{}).Where("git_server_id = ?", g.ID).Pluck("external_id", &importedIDs)
	imported := make(map[int]bool, len(importedIDs))
	for _, v := range importedIDs {
		imported[v] = true
	}

	out := make([]RemoteProject, 0, len(raw))
	for _, p := range raw {
		if isPendingDeletion(p) {
			continue
		}
		out = append(out, RemoteProject{
			ExternalID:    p.ID,
			Name:          p.Name,
			Path:          p.Path,
			FullPath:      p.PathWithNamespace,
			Description:   p.Description,
			HTTPURL:       p.HTTPURLToRepo,
			DefaultBranch: p.DefaultBranch,
			Imported:      imported[p.ID],
		})
	}
	// total 用不了 X-Total（simple=true 不带），调用方按"还有没有下一页"处理
	return out, len(out), nil
}

// ListRefs 列项目的分支或标签（kind = branch | tag）
func (s *GitServerService) ListRefs(id uint, projectID int, kind string) ([]GitRef, error) {
	g, err := s.Get(id)
	if err != nil {
		return nil, err
	}
	if g.Platform != "gitlab" {
		return nil, fmt.Errorf("目前只支持 GitLab 站点")
	}
	if projectID <= 0 {
		return nil, fmt.Errorf("缺少项目 ID")
	}
	if kind == "" {
		kind = "branch"
	}

	path := fmt.Sprintf("/projects/%d/repository/branches", projectID)
	if kind == "tag" {
		path = fmt.Sprintf("/projects/%d/repository/tags", projectID)
	}
	body, err := gitGet(*g, path, map[string]string{"per_page": "100"})
	if err != nil {
		return nil, err
	}

	if kind == "tag" {
		var tags []struct {
			Name   string `json:"name"`
			Commit struct {
				ID string `json:"id"`
			} `json:"commit"`
		}
		if err := json.Unmarshal(body, &tags); err != nil {
			return nil, fmt.Errorf("解析标签失败: %v", err)
		}
		out := make([]GitRef, 0, len(tags))
		for _, t := range tags {
			out = append(out, GitRef{Name: t.Name, Commit: shortSHA(t.Commit.ID)})
		}
		return out, nil
	}

	var branches []struct {
		Name    string `json:"name"`
		Default bool   `json:"default"`
		Commit  struct {
			ID string `json:"id"`
		} `json:"commit"`
	}
	if err := json.Unmarshal(body, &branches); err != nil {
		return nil, fmt.Errorf("解析分支失败: %v", err)
	}
	out := make([]GitRef, 0, len(branches))
	for _, b := range branches {
		out = append(out, GitRef{Name: b.Name, Default: b.Default, Commit: shortSHA(b.Commit.ID)})
	}
	return out, nil
}

// ImportProjects 把指定项目导入项目列表（已存在的按 external_id 更新元数据）
func (s *GitServerService) ImportProjects(id uint, projectIDs []int) (*SyncReposResult, error) {
	g, err := s.Get(id)
	if err != nil {
		return nil, err
	}
	if len(projectIDs) == 0 {
		return nil, fmt.Errorf("没有选择项目")
	}

	res := &SyncReposResult{}
	for _, pid := range projectIDs {
		body, err := gitGet(*g, fmt.Sprintf("/projects/%d", pid), nil)
		if err != nil {
			res.Skipped++
			res.Details = append(res.Details, fmt.Sprintf("项目 %d: %v", pid, err))
			continue
		}
		var p gitlabProject
		if err := json.Unmarshal(body, &p); err != nil {
			res.Skipped++
			res.Details = append(res.Details, fmt.Sprintf("项目 %d: 解析失败", pid))
			continue
		}
		res.Fetched++

		changed, err := s.upsertRepo(*g, p)
		if err != nil {
			res.Skipped++
			res.Details = append(res.Details, fmt.Sprintf("%s: %v", p.PathWithNamespace, err))
			continue
		}
		if changed {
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
