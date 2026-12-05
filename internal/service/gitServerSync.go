package service

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/ZebraOps/zebra-cicd/internal/model"
	"github.com/ZebraOps/zebra-cicd/pkg/timeutil"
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

// SyncRepos 拉取该站点下当前令牌可见的项目，按 external_path 认领/更新本地项目列表。
// 四个平台（gitlab / github / gitee / gitea）都走这条路：差异全部落在 listRemoteRepos 里。
func (s *GitServerService) SyncRepos(id uint) (*SyncReposResult, error) {
	g, err := s.Get(id)
	if err != nil {
		return nil, err
	}
	if !platformSyncable(g.Platform) {
		return nil, fmt.Errorf("暂不支持同步平台 %q（支持 gitlab / github / gitee / gitea）", g.Platform)
	}

	projects, err := s.listAllRemoteRepos(*g)
	if err != nil {
		return nil, err
	}

	res := &SyncReposResult{Fetched: len(projects)}
	for _, p := range projects {
		// GitLab 里「计划删除」的项目会被改名成 xxx-deletion_scheduled-<时间戳>，
		// 它们还不是真删掉，但对我们是噪声：同步进来只会让项目列表多两条僵尸
		if isPendingDeletionPath(p.FullPath) {
			res.Skipped++
			res.Details = append(res.Details, fmt.Sprintf("%s: 计划删除中，跳过", p.FullPath))
			continue
		}
		// 归档项目（GitLab/GitHub/Gitee 都有 archived 标记）同样跳过，
		// 但要在结果里说明原因，不要静默少几条
		if p.Archived {
			res.Skipped++
			res.Details = append(res.Details, fmt.Sprintf("%s: 已归档，跳过", p.FullPath))
			continue
		}

		created, err := s.upsertRepo(*g, p)
		if err != nil {
			res.Skipped++
			res.Details = append(res.Details, fmt.Sprintf("%s: %v", p.FullPath, err))
			continue
		}
		if created {
			res.Created++
		} else {
			res.Updated++
		}
	}

	g.LastTestAt = timeutil.Now()
	g.LastTestOK = true
	g.LastTestMsg = fmt.Sprintf("同步成功：新增 %d / 更新 %d", res.Created, res.Updated)
	_ = s.db.Model(&model.GitServer{}).Where("id = ?", g.ID).Updates(map[string]interface{}{
		"last_test_at": g.LastTestAt, "last_test_ok": true, "last_test_msg": g.LastTestMsg,
	}).Error

	return res, nil
}

// platformSyncable 哪些平台能整站同步。平台差异全在 listRemoteRepos 里，
// 同步主流程本身与平台无关，所以这里是唯一需要加平台的地方。
func platformSyncable(platform string) bool {
	switch platform {
	case "gitlab", "github", "gitee", "gitea":
		return true
	}
	return false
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

// fetchProjectLanguage 取项目的主语言（GitLab/Gitea 的项目列表不带这个字段；
// GitHub/Gitee 的仓库对象里直接有 language，不用额外请求）。
// 拿不到就返回空串，调用方保留原值——语言不是关键信息，不该因为它失败整次同步。
func fetchProjectLanguage(g model.GitServer, p remoteRepo) string {
	var path string
	switch g.Platform {
	case "gitlab":
		path = fmt.Sprintf("/projects/%d/languages", p.ID)
	case "gitea":
		// Gitea 的语言接口只认 owner/repo
		path = fmt.Sprintf("/repos/%s/languages", p.FullPath)
	default:
		return ""
	}
	body, err := gitGet(g, path, nil)
	if err != nil {
		return ""
	}
	var langs map[string]float64
	if err := json.Unmarshal(body, &langs); err != nil {
		return ""
	}
	best, bestPct := "", 0.0
	for name, pct := range langs {
		if pct > bestPct {
			best, bestPct = name, pct
		}
	}
	return normalizeLanguage(best)
}

// normalizeLanguage GitLab 的语言识别有些是文件后缀（tsx / jsx / sh），
// 项目列表里按"语言"理解会别扭，归一到常见叫法。
func normalizeLanguage(lang string) string {
	switch strings.ToLower(lang) {
	case "tsx", "ts", "typescript":
		return "typescript"
	case "jsx", "js", "javascript":
		return "javascript"
	case "sh", "shell", "bash":
		return "shell"
	case "dockerfile":
		return "dockerfile"
	}
	return strings.ToLower(lang)
}

// upsertRepo 把一个站点项目写进 repos：先按 external_path 认领，认不到再按地址归一化认领。
// 返回 created=true 表示是新建的。
func (s *GitServerService) upsertRepo(g model.GitServer, p remoteRepo) (created bool, err error) {
	language := normalizeLanguage(p.Language)
	if language == "" && (g.Platform == "gitlab" || g.Platform == "gitea") {
		language = normalizeLanguage(fetchProjectLanguage(g, p))
	}

	var existing model.Repo
	findErr := s.db.Where("git_server_id = ? AND external_path = ?", g.ID, p.FullPath).First(&existing).Error
	if findErr != nil && findErr != gorm.ErrRecordNotFound {
		return false, findErr
	}
	// 老数据没有 external_path/external_id：用归一化地址认领，避免同步后出现重复行
	if findErr == gorm.ErrRecordNotFound {
		norm := normalizeRepoURL(p.HTTPURL)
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
			CName:          uniqueRepoName(s.db, p.Name, p.FullPath),
			EName:          uniqueRepoName(s.db, p.Path, p.FullPath),
			RepoURL:        p.HTTPURL,
			RepoSSHURL:     p.SSHURL,
			RepoDesc:       p.Description,
			RepoNumber:     fmt.Sprint(p.ID),
			RepoLanguage:   language,
			GitServerID:    g.ID,
			ExternalID:     p.ID,
			ExternalPath:   p.FullPath,
			DefaultBranch:  defaultIfEmpty(p.DefaultBranch, g.DefaultBranch),
			RepoDeployType: "k8s",
		}
		if err := s.db.Create(&repo).Error; err != nil {
			return false, err
		}
		return true, nil
	}

	existing.RepoURL = p.HTTPURL
	existing.RepoSSHURL = p.SSHURL
	existing.RepoDesc = p.Description
	existing.RepoNumber = fmt.Sprint(p.ID)
	existing.GitServerID = g.ID
	existing.ExternalID = p.ID
	existing.ExternalPath = p.FullPath
	existing.DefaultBranch = defaultIfEmpty(p.DefaultBranch, g.DefaultBranch)
	if language != "" {
		existing.RepoLanguage = language
	}
	if err := s.db.Save(&existing).Error; err != nil {
		return false, err
	}
	return false, nil
}

// listAllRemoteRepos 分页把站点里所有项目拉下来（整站同步用，最多 1000 个）
func (s *GitServerService) listAllRemoteRepos(g model.GitServer) ([]remoteRepo, error) {
	all := make([]remoteRepo, 0, 100)
	for page := 1; page <= 10; page++ {
		batch, err := s.listRemoteRepos(g, "", page, 100)
		if err != nil {
			return nil, err
		}
		all = append(all, batch...)
		if len(batch) < 100 {
			break
		}
	}
	return all, nil
}

// isPendingDeletionPath GitLab 给"已计划删除"的项目改名，路径里带 deletion_scheduled
func isPendingDeletionPath(fullPath string) bool {
	v := strings.ToLower(fullPath)
	return strings.Contains(v, "deletion_scheduled") || strings.Contains(v, "deletion-scheduled")
}
