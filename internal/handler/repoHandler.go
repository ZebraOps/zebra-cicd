package handler

import (
	"github.com/ZebraOps/zebra-cicd/internal/model"
	"github.com/ZebraOps/zebra-cicd/internal/types"
	"gorm.io/gorm"
)

type RepoRepository struct {
	db *gorm.DB
}

func NewRepoRepository(db *gorm.DB) *RepoRepository {
	return &RepoRepository{db: db}
}

func (r *RepoRepository) Create(repo *model.Repo) error {
	return r.db.Create(repo).Error
}

func (r *RepoRepository) GetByID(id uint) (*model.Repo, error) {
	var repo model.Repo
	if err := r.db.Preload("Templates").Preload("DeploymentTemplates").First(&repo, id).Error; err != nil {
		return nil, err
	}
	return &repo, nil
}

// DeptCount 归属部门 + 项目数。带计数是因为「部门下有几个项目」直接决定这个筛选值有没有意义。
type DeptCount struct {
	Name  string `json:"name"`
	Count int64  `json:"count"`
}

// DistinctDepartments 项目里出现过的归属部门（去空、按项目数降序）。
func (r *RepoRepository) DistinctDepartments() ([]DeptCount, error) {
	var rows []DeptCount
	err := r.db.Model(&model.Repo{}).
		Select("repo_department as name, count(*) as count").
		Where("repo_department IS NOT NULL AND repo_department <> ''").
		Group("repo_department").Order("count desc, repo_department").Scan(&rows).Error
	return rows, err
}

func (r *RepoRepository) List() ([]model.Repo, error) {
	var repos []model.Repo
	if err := r.db.Preload("Templates").Preload("DeploymentTemplates").Find(&repos).Error; err != nil {
		return nil, err
	}
	return repos, nil
}

func (r *RepoRepository) Update(repo *model.Repo) error {
	return r.db.Save(repo).Error
}

func (r *RepoRepository) Delete(id uint) error {
	// 1. 先删除关联的 application_deployments（最深的外键约束）
	if err := r.db.Where("application_id IN (SELECT id FROM applications WHERE repo_id = ?)", id).Delete(&model.ApplicationDeployment{}).Error; err != nil {
		return err
	}
	// 2. 再删除关联的 applications
	if err := r.db.Where("repo_id = ?", id).Delete(&model.Application{}).Error; err != nil {
		return err
	}
	// 3. 删除多对多关联 repo_templates
	if err := r.db.Exec("DELETE FROM repo_templates WHERE repo_id = ?", id).Error; err != nil {
		return err
	}
	// 4. 删除多对多关联 repo_deployment_templates
	if err := r.db.Exec("DELETE FROM repo_deployment_templates WHERE repo_id = ?", id).Error; err != nil {
		return err
	}
	// 5. 最后删除 repo 本身
	return r.db.Delete(&model.Repo{}, id).Error
}

func (r *RepoRepository) GetByEName(eName string) (*model.Repo, error) {
	var repo model.Repo
	if err := r.db.Preload("Templates").Preload("DeploymentTemplates").Where("e_name = ?", eName).First(&repo).Error; err != nil {
		return nil, err
	}
	return &repo, nil
}

// ListWithConditions 根据条件分页获取仓库列表
func (r *RepoRepository) ListWithConditions(conditions types.RepoQueryConditions, page, size int) ([]model.RepoResp, int64, error) {
	var repos []model.RepoResp
	var total int64

	offset := (page - 1) * size

	// 构建查询条件
	db := r.db.Model(&model.Repo{})

	if conditions.CName != "" {
		db = db.Where("c_name LIKE ?", "%"+conditions.CName+"%")
	}

	if conditions.EName != "" {
		db = db.Where("e_name LIKE ?", "%"+conditions.EName+"%")
	}

	if conditions.RestrictRepos {
		if len(conditions.AllowedRepoIDs) == 0 {
			// 没有任何项目授权：直接返回空结果，别让 SQL 走到 IN ()
			return []model.RepoResp{}, 0, nil
		}
		db = db.Where("id IN ?", conditions.AllowedRepoIDs)
	}

	if conditions.Department != "" {
		db = db.Where("repo_department LIKE ?", "%"+conditions.Department+"%")
	}

	if conditions.Language != "" {
		// 语言表的 name 是 Python/Node 这种首字母大写，repos 里同步进来的是小写，
		// 用 LIKE 会一条都查不到（实测按「开发语言」筛选列表为空）
		db = db.Where("LOWER(repo_language) LIKE LOWER(?)", "%"+conditions.Language+"%")
	}

	if conditions.Manager != "" {
		db = db.Where("repo_manager LIKE ?", "%"+conditions.Manager+"%")
	}

	// 仓库来源站点。0（手工新增/历史数据）也是有效筛选值，所以只在指针非空时加条件。
	if conditions.GitServerID != nil {
		db = db.Where("git_server_id = ?", *conditions.GitServerID)
	}

	// 获取总数
	if err := db.Count(&total).Error; err != nil {
		return nil, 0, err
	}

	// 获取分页数据
	if err := db.Offset(offset).Limit(size).Order("id DESC").Find(&repos).Error; err != nil {
		return nil, 0, err
	}

	// 补「来源站点」显示名：只返回 id 的话列表里看不出这个项目是从哪同步来的。
	if len(repos) > 0 {
		ids := make([]uint, 0, len(repos))
		for _, r := range repos {
			if r.GitServerID != 0 {
				ids = append(ids, r.GitServerID)
			}
		}
		if len(ids) > 0 {
			var servers []model.GitServer
			if err := r.db.Model(&model.GitServer{}).Select("id", "name", "platform").
				Where("id IN ?", ids).Find(&servers).Error; err == nil {
				byID := make(map[uint]model.GitServer, len(servers))
				for _, s := range servers {
					byID[s.ID] = s
				}
				for i := range repos {
					if s, ok := byID[repos[i].GitServerID]; ok {
						repos[i].GitServerName = s.Name
						repos[i].GitServerPlatform = s.Platform
					}
				}
			}
		}
	}
	// 获取分页数据，并预加载关联模板
	//if err := db.Offset(offset).Limit(size).Preload("Templates").Preload("DeploymentTemplates").Order("id DESC").Find(&repos).Error; err != nil {
	//	return nil, 0, err
	//}

	return repos, total, nil
}
