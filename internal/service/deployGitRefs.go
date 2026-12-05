package service

import (
	"fmt"
	"strings"

	"github.com/ZebraOps/zebra-cicd/internal/model"
)

// GitRefsForApplication 「构建任务」选 Git 引用的数据源：
// 应用 → 仓库 → 该仓库所属的代码仓库站点（配置管理 → 代码仓库）→ 拉分支/标签。
//
// kind 传空时按部署配置里的 build_source 决定（branch/tag），
// 这样用户选完应用+环境，表单里直接就是"该用分支还是标签"，不用自己判断。
func (s *DeployService) GitRefsForApplication(appID, envID uint, kind, search string) (string, []GitRef, error) {
	pre, err := s.ResolvePreflight(appID, envID)
	if err != nil {
		return "", nil, err
	}
	if pre.RepoID == 0 {
		return "", nil, fmt.Errorf("应用没有关联仓库")
	}

	var repo model.Repo
	if err := s.db.First(&repo, pre.RepoID).Error; err != nil {
		return "", nil, fmt.Errorf("仓库不存在: %v", err)
	}
	if repo.GitServerID == 0 || repo.ExternalPath == "" {
		return "", nil, fmt.Errorf("仓库「%s」还没有关联代码仓库站点，请先在「项目管理」里从代码仓库导入或同步一次", repo.CName)
	}

	// 注意顺序：先判断「调用方没传」，再归一化。反过来的话空串会被归成 tag，
	// 就永远走不到「按部署配置的发布源」这条分支（实测：配了 release 仍返回全部 tag）。
	if strings.TrimSpace(kind) == "" {
		kind = NormalizeBuildSource(pre.BuildSource)
	} else {
		kind = NormalizeBuildSource(kind)
	}
	// release 源本质是「带前缀的 tag 列表」：给前端的仍然是 tag 列表，只是按前缀过滤
	listKind := kind
	if listKind == "release" {
		listKind = "tag"
	}

	svc := NewGitServerService(s.db)
	refs, err := svc.ListRefs(repo.GitServerID, repo.ExternalPath, listKind, search)
	if err != nil {
		return kind, nil, err
	}
	if kind == "release" && pre.ReleasePrefix != "" {
		kept := make([]GitRef, 0, len(refs))
		for _, r := range refs {
			if strings.HasPrefix(r.Name, pre.ReleasePrefix) {
				kept = append(kept, r)
			}
		}
		refs = kept
	}
	return kind, refs, nil
}
