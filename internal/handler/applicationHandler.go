package handler

import (
	"github.com/ZebraOps/zebra-cicd/internal/model"
	"gorm.io/gorm"
)

type ApplicationRepository struct {
	db *gorm.DB
}

func NewApplicationRepository(db *gorm.DB) *ApplicationRepository {
	return &ApplicationRepository{db: db}
}

// Create 创建应用服务（返回持久化后的实体，包含ID和时间戳）
func (r *ApplicationRepository) Create(application *model.Application) error {
	return r.db.Create(application).Error
}

// GetByID 根据ID获取应用服务
func (r *ApplicationRepository) GetByID(id uint) (*model.Application, error) {
	var application model.Application
	if err := r.db.Preload("Repo").Preload("Deployments").First(&application, id).Error; err != nil {
		return nil, err
	}
	return &application, nil
}

// ListByRepoID 根据仓库ID获取应用服务列表
func (r *ApplicationRepository) ListByRepoID(repoID uint) ([]model.Application, error) {
	var applications []model.Application
	if err := r.db.Where("repo_id = ?", repoID).Preload("Deployments").Find(&applications).Error; err != nil {
		return nil, err
	}
	return applications, nil
}

// Update 更新应用服务
func (r *ApplicationRepository) Update(application *model.Application) error {
	return r.db.Save(application).Error
}

// Delete 删除应用服务
func (r *ApplicationRepository) Delete(id uint) error {
	return r.db.Delete(&model.Application{}, id).Error
}

// GetApplicationsWithDeploymentCount 获取应用服务列表并包含部署配置数量
func (r *ApplicationRepository) GetApplicationsWithDeploymentCount(repoID uint) ([]model.ApplicationResponse, error) {
	var applications []model.Application
	if err := r.db.Where("repo_id = ?", repoID).Find(&applications).Error; err != nil {
		return nil, err
	}

	var responses []model.ApplicationResponse
	for _, app := range applications {
		var count int64
		r.db.Model(&model.ApplicationDeployment{}).Where("application_id = ?", app.ID).Count(&count)

		response := model.ApplicationResponse{
			ID:                        app.ID,
			RepoID:                    app.RepoID,
			CName:                     app.CName,
			EName:                     app.EName,
			ListenPort:                app.ListenPort,
			HealthCheckType:           app.HealthCheckType,
			HealthCheckURL:            app.HealthCheckURL,
			HealthCheckExpectedStatus: app.HealthCheckExpectedStatus,
			HealthCheckBodyContains:   app.HealthCheckBodyContains,
			HealthCheckHeaders:        app.HealthCheckHeaders,
			Description:               app.Description,
			ImageName:                 app.ImageName,
			HarborProject:             app.HarborProject,
			CreatedAt:                 app.CreatedAt,
			UpdatedAt:                 app.UpdatedAt,
			DeploymentCount:           count,
		}
		responses = append(responses, response)
	}

	return responses, nil
}

// GetAllApplicationsWithDeploymentCount 获取全部应用服务（不按仓库过滤）。
// 发布任务页的「应用」筛选要给所有应用，而列表接口原来是按 repo_id 强制的，
// 前端没有仓库上下文时就会 400，下拉框永远是空的（页面上显示 #1）。
func (r *ApplicationRepository) GetAllApplicationsWithDeploymentCount() ([]model.ApplicationResponse, error) {
	var applications []model.Application
	if err := r.db.Order("id DESC").Find(&applications).Error; err != nil {
		return nil, err
	}

	responses := make([]model.ApplicationResponse, 0, len(applications))
	for _, app := range applications {
		var count int64
		r.db.Model(&model.ApplicationDeployment{}).Where("application_id = ?", app.ID).Count(&count)
		responses = append(responses, model.ApplicationResponse{
			ID:                        app.ID,
			RepoID:                    app.RepoID,
			CName:                     app.CName,
			EName:                     app.EName,
			ListenPort:                app.ListenPort,
			HealthCheckType:           app.HealthCheckType,
			HealthCheckURL:            app.HealthCheckURL,
			HealthCheckExpectedStatus: app.HealthCheckExpectedStatus,
			HealthCheckBodyContains:   app.HealthCheckBodyContains,
			HealthCheckHeaders:        app.HealthCheckHeaders,
			Description:               app.Description,
			ImageName:                 app.ImageName,
			HarborProject:             app.HarborProject,
			CreatedAt:                 app.CreatedAt,
			UpdatedAt:                 app.UpdatedAt,
			DeploymentCount:           count,
		})
	}
	return responses, nil
}

// ApplicationDeploymentRepository 应用部署配置Repository
type ApplicationDeploymentRepository struct {
	db *gorm.DB
}

func NewApplicationDeploymentRepository(db *gorm.DB) *ApplicationDeploymentRepository {
	return &ApplicationDeploymentRepository{db: db}
}

// Create 创建应用部署配置
func (r *ApplicationDeploymentRepository) Create(deployment *model.ApplicationDeployment) error {
	return r.db.Create(deployment).Error
}

// GetByID 根据ID获取应用部署配置
func (r *ApplicationDeploymentRepository) GetByID(id uint) (*model.ApplicationDeployment, error) {
	var deployment model.ApplicationDeployment
	if err := r.db.Preload("Application").Preload("Environment").
		Preload("BuildTemplate").Preload("DeploymentTemplate").First(&deployment, id).Error; err != nil {
		return nil, err
	}
	return &deployment, nil
}

// ListByApplicationID 根据应用服务ID获取部署配置列表
func (r *ApplicationDeploymentRepository) ListByApplicationID(appID uint) ([]model.ApplicationDeployment, error) {
	var deployments []model.ApplicationDeployment
	if err := r.db.Where("application_id = ?", appID).
		Preload("Environment").
		Preload("BuildTemplate").Preload("DeploymentTemplate").Find(&deployments).Error; err != nil {
		return nil, err
	}
	return deployments, nil
}

// ListByEnvironmentID 根据环境ID获取部署配置列表
func (r *ApplicationDeploymentRepository) ListByEnvironmentID(envID uint) ([]model.ApplicationDeployment, error) {
	var deployments []model.ApplicationDeployment
	if err := r.db.Where("environment_id = ?", envID).
		Preload("Application").Preload("Environment").
		Preload("K8sCluster").Preload("BuildTemplate").
		Preload("DeploymentTemplate").Find(&deployments).Error; err != nil {
		return nil, err
	}
	return deployments, nil
}

// Update 更新应用部署配置
// Update 显式列出要写的列。
//
// 原来用 Save 整行保存，新加的两列（deployment_template_id 的重新绑定、
// params_override 环境级覆盖）实测写不进去：结构体里是 nil/空串时 Save 的
// 语义含糊，而这两列恰恰常用「清空」表示「回到上层默认」。
// 用 Updates(map) 显式赋值，nil 就是 NULL、空串就是空串，行为可预期。
func (r *ApplicationDeploymentRepository) Update(deployment *model.ApplicationDeployment) error {
	return r.db.Model(&model.ApplicationDeployment{}).
		Where("id = ?", deployment.ID).
		Updates(map[string]interface{}{
			"environment_id":           deployment.EnvironmentID,
			"description":              deployment.Description,
			"build_source":             deployment.BuildSource,
			"release_prefix":           deployment.ReleasePrefix,
			"build_template_id":        deployment.BuildTemplateID,
			"deployment_template_id":   deployment.DeploymentTemplateID,
			"platform_credential_id":   deployment.PlatformCredentialID,
			"k8s_cluster_id":           deployment.K8sClusterID,
			"k8s_namespace":            deployment.K8sNamespace,
			"health_check_all_pods":    deployment.HealthCheckAllPods,
			"auto_rollback_on_failure": deployment.AutoRollbackOnFailure,
			"params_override":          deployment.ParamsOverride,
		}).Error
}

// Delete 删除应用部署配置
func (r *ApplicationDeploymentRepository) Delete(id uint) error {
	return r.db.Delete(&model.ApplicationDeployment{}, id).Error
}

// CheckUniqueDeployment 检查环境和集群组合的唯一性
func (r *ApplicationDeploymentRepository) CheckUniqueDeployment(appID, envID uint, excludeID *uint) (bool, error) {
	query := r.db.Model(&model.ApplicationDeployment{}).
		Where("application_id = ? AND environment_id = ?", appID, envID)

	if excludeID != nil {
		query = query.Where("id != ?", *excludeID)
	}

	var count int64
	if err := query.Count(&count).Error; err != nil {
		return false, err
	}

	return count == 0, nil
}
