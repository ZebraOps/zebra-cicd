package service

import (
	"fmt"
	"sort"
	"strconv"
	"strings"

	"github.com/ZebraOps/zebra-cicd/internal/model"
)

// NormalizeBuildSource 发布源归一化：tag / branch / release 三种，空值当 tag。
//
// 之前只有 tag 和 branch 两个取值，而且不做校验——写个 "relase"（拼错）
// 会被当成 branch 静默处理，用户以为按 release 发的，实际拉的是分支头。
func NormalizeBuildSource(v string) string {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "branch":
		return "branch"
	case "release":
		return "release"
	default:
		return "tag"
	}
}

// ValidateBuildSource 保存配置时的校验：只允许三个值，release 必须给前缀。
func ValidateBuildSource(source, prefix string) error {
	s := strings.ToLower(strings.TrimSpace(source))
	switch s {
	case "", "tag", "branch":
		return nil
	case "release":
		if strings.TrimSpace(prefix) == "" {
			return fmt.Errorf("发布源选了 release，必须填写 tag 前缀（例如 v1.）")
		}
		return nil
	default:
		return fmt.Errorf("发布源只能是 tag / branch / release，收到 %q", source)
	}
}

// LatestTagByPrefix 取「以 prefix 开头的最新 tag」。
//
// 排序用版本感知比较：v1.9 与 v1.10 按字符串排会把 v1.9 当成更新的那个。
// 同一前缀下没有标签时返回错误，让发布在提交阶段就失败，而不是拿个空 ref 去构建。
func (s *DeployService) LatestTagByPrefix(repoID uint, prefix string) (string, error) {
	var repo model.Repo
	if err := s.db.First(&repo, repoID).Error; err != nil {
		return "", fmt.Errorf("仓库不存在: %v", err)
	}
	if repo.GitServerID == 0 || repo.ExternalPath == "" {
		return "", fmt.Errorf("仓库「%s」还没有关联代码仓库站点", repo.CName)
	}
	svc := NewGitServerService(s.db)
	refs, err := svc.ListRefs(repo.GitServerID, repo.ExternalPath, "tag", "")
	if err != nil {
		return "", fmt.Errorf("拉取标签失败: %v", err)
	}
	prefix = strings.TrimSpace(prefix)
	matched := make([]string, 0, len(refs))
	for _, r := range refs {
		if strings.HasPrefix(r.Name, prefix) {
			matched = append(matched, r.Name)
		}
	}
	if len(matched) == 0 {
		return "", fmt.Errorf("没有以 %q 开头的标签，检查发布源的 tag 前缀", prefix)
	}
	sort.Slice(matched, func(i, j int) bool { return versionLess(matched[i], matched[j]) })
	return matched[len(matched)-1], nil
}

// versionLess 版本号感知比较：数字段按数值比，其余按字典序。
// v1.9.12 < v1.10.0；v2.0.0-rc1 < v2.0.0。
func versionLess(a, b string) bool {
	as, bs := splitVersion(a), splitVersion(b)
	for i := 0; i < len(as) && i < len(bs); i++ {
		x, y := as[i], bs[i]
		xn, xerr := strconv.Atoi(x)
		yn, yerr := strconv.Atoi(y)
		if xerr == nil && yerr == nil {
			if xn != yn {
				return xn < yn
			}
			continue
		}
		if x != y {
			return x < y
		}
	}
	// 段数不同：多出来的是数字段（1.0 → 1.0.1）说明更新；
	// 多出来的是后缀（2.0.0 → 2.0.0-rc1）说明是预发布，反而更旧。
	if len(as) == len(bs) {
		return false
	}
	if len(as) < len(bs) {
		if _, err := strconv.Atoi(bs[len(as)]); err == nil {
			return true
		}
		return false
	}
	if _, err := strconv.Atoi(as[len(bs)]); err == nil {
		return false
	}
	return true
}

func splitVersion(v string) []string {
	v = strings.TrimPrefix(strings.TrimSpace(v), "v")
	return strings.FieldsFunc(v, func(r rune) bool {
		return r == '.' || r == '-' || r == '_' || r == '/'
	})
}
