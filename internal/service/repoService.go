package service

import (
	"fmt"

	"github.com/ZebraOps/zebra-cicd/internal/core"
	"github.com/ZebraOps/zebra-cicd/internal/handler"
	"github.com/ZebraOps/zebra-cicd/internal/model"
	"github.com/ZebraOps/zebra-cicd/internal/types"
	"gorm.io/gorm"
)

type RepoService struct {
	repoRepo      *handler.RepoRepository
	gitlabClient  *core.GitLabClient
	gitlabBaseURL string
	// db 用于「项目 → 应用」的聚合查询（应用数、详情页应用列表、删除前的占用检查）
	db *gorm.DB
}

func NewRepoService(
	repoRepo *handler.RepoRepository,
	gitlabClient *core.GitLabClient,
	gitlabBaseURL string,
	db *gorm.DB) *RepoService {
	return &RepoService{
		repoRepo:      repoRepo,
		gitlabClient:  gitlabClient,
		gitlabBaseURL: gitlabBaseURL,
		db:            db,
	}
}

func (s *RepoService) CreateRepo(repo *model.Repo) error {
	return s.repoRepo.Create(repo)
}

func (s *RepoService) GetRepoByID(id uint) (*model.Repo, error) {
	return s.repoRepo.GetByID(id)
}

func (s *RepoService) ListRepos() ([]model.Repo, error) {
	return s.repoRepo.List()
}

// DistinctDepartments 项目里出现过的归属部门 + 项目数。
// 前端「组织过滤」的下拉直接用它：repo_department 是自由文本，跟 RBAC 的组织树不是同一份数据。
// 之前用组织树当选项，选「斑马科技」这种父级部门会一个项目都查不到（库里存的是「Python组」）。
func (s *RepoService) DistinctDepartments() ([]handler.DeptCount, error) {
	return s.repoRepo.DistinctDepartments()
}

func (s *RepoService) UpdateRepo(repo *model.Repo) error {
	return s.repoRepo.Update(repo)
}

func (s *RepoService) DeleteRepo(id uint) error {
	// 项目下有应用就不许删：应用一旦被删，它的部署配置和历史发布就失去了归属。
	var n int64
	if err := s.db.Model(&model.Application{}).Where("repo_id = ?", id).Count(&n).Error; err != nil {
		return err
	}
	if n > 0 {
		return fmt.Errorf("项目下还有 %d 个应用，请先在项目详情里删除应用", n)
	}
	return s.repoRepo.Delete(id)
}

// GetRepoInfoFromGitLab 根据id从GitLab获取仓库地址
func (s *RepoService) GetRepoInfoFromGitLab(id string) (*types.Project, error) {
	// 在 service 层调用时
	project, err := s.gitlabClient.GetProject(id)
	if err != nil {
		return nil, fmt.Errorf("project not found: %v", err)
	}

	return project, nil
}

// ListReposWithConditions 根据条件分页获取仓库列表
func (s *RepoService) ListReposWithConditions(conditions types.RepoQueryConditions, page, size int) ([]model.RepoResp, int64, error) {
	repos, total, err := s.repoRepo.ListWithConditions(conditions, page, size)
	if err != nil {
		return nil, 0, err
	}
	s.enrichRepos(repos)
	return repos, total, nil
}

// enrichRepos 补「应用数」与「默认模板名」。
// 列表页要显示「这个项目下有几个应用」，不补的话只能前端逐个查——项目多起来就是 N+1。
func (s *RepoService) enrichRepos(repos []model.RepoResp) {
	if len(repos) == 0 {
		return
	}
	ids := make([]uint, 0, len(repos))
	for _, r := range repos {
		ids = append(ids, r.ID)
	}

	var counts []struct {
		RepoID uint
		N      int64
	}
	s.db.Model(&model.Application{}).Select("repo_id, count(*) as n").Where("repo_id IN ?", ids).Group("repo_id").Scan(&counts)
	byRepo := make(map[uint]int64, len(counts))
	for _, c := range counts {
		byRepo[c.RepoID] = c.N
	}

	// 模板名：批量取，避免每个项目两次查询
	btIDs, dtIDs := []uint{}, []uint{}
	for _, r := range repos {
		if r.BuildTemplateID != nil && *r.BuildTemplateID > 0 {
			btIDs = append(btIDs, *r.BuildTemplateID)
		}
		if r.DeploymentTemplateID != nil && *r.DeploymentTemplateID > 0 {
			dtIDs = append(dtIDs, *r.DeploymentTemplateID)
		}
	}
	btNames, dtNames := map[uint]string{}, map[uint]string{}
	if len(btIDs) > 0 {
		var rows []struct {
			ID   uint
			Name string
		}
		s.db.Model(&model.BuildTemplate{}).Select("id, name").Where("id IN ?", btIDs).Scan(&rows)
		for _, r := range rows {
			btNames[r.ID] = r.Name
		}
	}
	if len(dtIDs) > 0 {
		var rows []struct {
			ID          uint
			Name        string
			DisplayName string
		}
		s.db.Model(&model.DeploymentTemplate{}).Select("id, name, display_name").Where("id IN ?", dtIDs).Scan(&rows)
		for _, r := range rows {
			if r.DisplayName != "" {
				dtNames[r.ID] = r.DisplayName
			} else {
				dtNames[r.ID] = r.Name
			}
		}
	}

	for i := range repos {
		repos[i].AppCount = byRepo[repos[i].ID]
		if repos[i].BuildTemplateID != nil {
			repos[i].BuildTemplateName = btNames[*repos[i].BuildTemplateID]
		}
		if repos[i].DeploymentTemplateID != nil {
			repos[i].DeploymentTemplateName = dtNames[*repos[i].DeploymentTemplateID]
		}
	}
}

// RepoDetail 项目详情页一次请求拿全：仓库信息 + 应用列表
type RepoDetail struct {
	Repo         model.RepoResp              `json:"repo"`
	Applications []model.ApplicationResponse `json:"applications"`
}

// GetRepoDetail 项目详情：上半段仓库基础信息，下半段基于它创建的应用
func (s *RepoService) GetRepoDetail(id uint) (*RepoDetail, error) {
	repo, err := s.repoRepo.GetByID(id)
	if err != nil {
		return nil, fmt.Errorf("项目不存在: %v", err)
	}
	detail := &RepoDetail{Applications: []model.ApplicationResponse{}}
	// 复用列表的富化逻辑：单独查一次再包成 RepoResp
	var resp model.RepoResp
	// Table("repos") 必须显式指定：RepoResp 不是 model，GORM 会去查 repos_resps
	if err := s.db.Table("repos").Where("id = ?", id).First(&resp).Error; err == nil {
		list := []model.RepoResp{resp}
		s.enrichRepos(list)
		detail.Repo = list[0]
	} else {
		detail.Repo = model.RepoResp{ID: repo.ID, CName: repo.CName, EName: repo.EName}
	}

	if err := s.db.Table("applications").Where("repo_id = ?", id).Order("id DESC").Find(&detail.Applications).Error; err != nil {
		return nil, err
	}
	for i := range detail.Applications {
		var n int64
		s.db.Model(&model.ApplicationDeployment{}).
			Where("application_id = ?", detail.Applications[i].ID).Count(&n)
		detail.Applications[i].DeploymentCount = n
	}
	return detail, nil
}
