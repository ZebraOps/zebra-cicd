package service

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/ZebraOps/ZebraCICD/internal/model"
	"github.com/ZebraOps/ZebraCICD/pkg/timeutil"
	"gorm.io/gorm"
)

// 从代码仓库站点把项目（仓库）同步进「项目管理 → 项目列表」。
//
// 为什么需要：项目列表原来只能一条条手填，而站点里有多少仓库、地址是什么，
// GitLab API 本来就知道。同步是幂等的：按 external_id（站点内的项目 ID）认领，
// 已存在的只更新元数据，不会重复建。

// SyncReposResult 同步结果
type SyncReposResult struct {
	Fetched int      `json:"fetched"`
	Created int      `json:"created"`
	Updated int      `json:"updated"`
	Skipped int      `json:"skipped"`
	Details []string `json:"details,omitempty"`
}

type gitlabProject struct {
	ID                int    `json:"id"`
	Name              string `json:"name"`
	Path              string `json:"path"`
	PathWithNamespace string `json:"path_with_namespace"`
	Description       string `json:"description"`
	HTTPURLToRepo     string `json:"http_url_to_repo"`
	SSHURLToRepo      string `json:"ssh_url_to_repo"`
	DefaultBranch     string `json:"default_branch"`
	Visibility        string `json:"visibility"`
	Archived          bool   `json:"archived"`
}

// SyncRepos 拉取该站点下当前令牌可见的项目，按 external_id 认领/更新本地项目列表
func (s *GitServerService) SyncRepos(id uint) (*SyncReposResult, error) {
	g, err := s.Get(id)
	if err != nil {
		return nil, err
	}
	if g.Platform != "gitlab" {
		return nil, fmt.Errorf("目前只支持从 GitLab 同步项目（当前平台: %s）", g.Platform)
	}

	projects, err := fetchGitLabProjects(*g)
	if err != nil {
		return nil, err
	}

	res := &SyncReposResult{Fetched: len(projects)}
	for _, p := range projects {
		if p.Archived {
			res.Skipped++
			res.Details = append(res.Details, fmt.Sprintf("%s: 已归档，跳过", p.PathWithNamespace))
			continue
		}

		var existing model.Repo
		findErr := s.db.Where("git_server_id = ? AND external_id = ?", g.ID, p.ID).First(&existing).Error
		if findErr != nil && findErr != gorm.ErrRecordNotFound {
			return nil, findErr
		}
		// 老数据没有 git_server_id/external_id：用仓库地址认领，避免同步后出现重复行。
		// 地址要归一化再比——手工建的记录常写成 .../todo-service 而没有 .git 后缀。
		if findErr == gorm.ErrRecordNotFound {
			norm := normalizeRepoURL(p.HTTPURLToRepo)
			var candidates []model.Repo
			if e := s.db.Where("repo_url ILIKE ?", "%"+lastPathSegment(norm)+"%").Limit(20).Find(&candidates).Error; e == nil {
				for _, c := range candidates {
					if normalizeRepoURL(c.RepoURL) == norm {
						existing, findErr = c, nil
						break
					}
				}
			}
		}

		if findErr == gorm.ErrRecordNotFound {
			repo := model.Repo{
				CName:          uniqueRepoName(s.db, p.Name, p.PathWithNamespace),
				EName:          uniqueRepoName(s.db, p.Path, p.PathWithNamespace),
				RepoURL:        p.HTTPURLToRepo,
				RepoSSHURL:     p.SSHURLToRepo,
				RepoDesc:       p.Description,
				RepoNumber:     fmt.Sprint(p.ID),
				RepoLanguage:   "",
				GitServerID:    g.ID,
				ExternalID:     p.ID,
				DefaultBranch:  defaultIfEmpty(p.DefaultBranch, g.DefaultBranch),
				RepoDeployType: "k8s",
			}
			if err := s.db.Create(&repo).Error; err != nil {
				res.Skipped++
				res.Details = append(res.Details, fmt.Sprintf("%s: 创建失败（%v）", p.PathWithNamespace, err))
				continue
			}
			res.Created++
			continue
		}

		existing.RepoURL = p.HTTPURLToRepo
		existing.RepoSSHURL = p.SSHURLToRepo
		existing.RepoDesc = p.Description
		existing.RepoNumber = fmt.Sprint(p.ID)
		existing.GitServerID = g.ID
		existing.ExternalID = p.ID
		existing.DefaultBranch = defaultIfEmpty(p.DefaultBranch, g.DefaultBranch)
		if err := s.db.Save(&existing).Error; err != nil {
			res.Skipped++
			res.Details = append(res.Details, fmt.Sprintf("%s: 更新失败（%v）", p.PathWithNamespace, err))
			continue
		}
		res.Updated++
	}

	g.LastTestAt = timeutil.Now()
	g.LastTestOK = true
	g.LastTestMsg = fmt.Sprintf("同步成功：新增 %d / 更新 %d", res.Created, res.Updated)
	_ = s.db.Model(&model.GitServer{}).Where("id = ?", g.ID).Updates(map[string]interface{}{
		"last_test_at": g.LastTestAt, "last_test_ok": true, "last_test_msg": g.LastTestMsg,
	}).Error

	return res, nil
}

// uniqueRepoName c_name / e_name 都是唯一索引：站点里可能有同名项目（不同 group），
// 撞了就退化成 path_with_namespace，保证同步不因为重名整体失败。
func uniqueRepoName(db *gorm.DB, want, fallback string) string {
	var count int64
	db.Model(&model.Repo{}).Where("c_name = ? OR e_name = ?", want, want).Count(&count)
	if count == 0 {
		return want
	}
	return fallback
}

func defaultIfEmpty(v, fallback string) string {
	if strings.TrimSpace(v) != "" {
		return v
	}
	return fallback
}

// fetchGitLabProjects 分页拉取当前令牌可见的项目（按最近活动排序，最多 1000 个）
func fetchGitLabProjects(g model.GitServer) ([]gitlabProject, error) {
	base := strings.TrimRight(g.APIURL, "/")
	if !strings.Contains(base, "/api/") {
		base += "/api/v4"
	}

	client := &http.Client{Timeout: 20 * time.Second}
	all := make([]gitlabProject, 0, 100)

	for page := 1; page <= 10; page++ {
		url := fmt.Sprintf("%s/projects?membership=true&per_page=100&page=%d&order_by=last_activity_at&simple=false", base, page)
		req, err := http.NewRequest(http.MethodGet, url, nil)
		if err != nil {
			return nil, err
		}
		req.Header.Set("PRIVATE-TOKEN", strings.TrimSpace(g.Token))

		resp, err := client.Do(req)
		if err != nil {
			return nil, fmt.Errorf("请求 GitLab 失败: %v", humanizeGitError(err))
		}
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
		resp.Body.Close()

		if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
			return nil, fmt.Errorf("认证失败（%d）：令牌无效或没有 read_api 权限", resp.StatusCode)
		}
		if resp.StatusCode >= 300 {
			return nil, fmt.Errorf("GitLab 返回 %d：%s", resp.StatusCode, snippet(body))
		}

		var batch []gitlabProject
		if err := json.Unmarshal(body, &batch); err != nil {
			return nil, fmt.Errorf("解析项目列表失败: %v", err)
		}
		all = append(all, batch...)
		if len(batch) < 100 {
			break
		}
	}
	return all, nil
}

// normalizeRepoURL 去掉末尾斜杠和 .git 后缀，统一小写，用于"同一个仓库"的判定
func normalizeRepoURL(u string) string {
	v := strings.ToLower(strings.TrimSpace(u))
	v = strings.TrimSuffix(v, "/")
	v = strings.TrimSuffix(v, ".git")
	return v
}

// lastPathSegment 取 URL 最后一段（用于 ILIKE 缩小候选集，避免全表扫）
func lastPathSegment(u string) string {
	parts := strings.Split(u, "/")
	if len(parts) == 0 {
		return u
	}
	return parts[len(parts)-1]
}
