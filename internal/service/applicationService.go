package service

import (
	"fmt"
	"strings"

	"github.com/ZebraOps/zebra-cicd/internal/handler"
	"github.com/ZebraOps/zebra-cicd/internal/model"
	"github.com/ZebraOps/zebra-cicd/internal/platformconfig"
	"gorm.io/gorm"
)

type ApplicationService struct {
	appRepo    *handler.ApplicationRepository
	deployRepo *handler.ApplicationDeploymentRepository
	db         *gorm.DB
}

func NewApplicationService(
	appRepo *handler.ApplicationRepository,
	deployRepo *handler.ApplicationDeploymentRepository,
	db *gorm.DB) *ApplicationService {
	return &ApplicationService{
		appRepo:    appRepo,
		deployRepo: deployRepo,
		db:         db,
	}
}

// CreateApplication 创建应用服务
func (s *ApplicationService) CreateApplication(req *model.ApplicationRequest) (*model.ApplicationResponse, error) {
	// 应用必须属于一个项目：应用只能从项目详情里创建，
	// 否则会建出没有仓库的孤儿应用（发不出去，也说不清归属）
	if req.RepoID == 0 {
		return nil, fmt.Errorf("应用必须属于一个项目，请从项目详情页新建应用")
	}
	// 验证项目（仓库）是否存在
	var repo model.Repo
	if err := s.db.First(&repo, req.RepoID).Error; err != nil {
		return nil, fmt.Errorf("项目不存在: %v", err)
	}

	// 验证应用服务名称唯一性（在同一仓库内）
	var existingApp model.Application
	if err := s.db.Where("repo_id = ? AND (c_name = ? OR e_name = ?)", req.RepoID, req.CName, req.EName).First(&existingApp).Error; err == nil {
		return nil, fmt.Errorf("应用服务名称已存在")
	}

	app := &model.Application{
		ApplicationRequest: *req,
	}

	if err := s.appRepo.Create(app); err != nil {
		return nil, err
	}

	resp := &model.ApplicationResponse{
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
		DeploymentCount:           0,
	}
	return resp, nil
}

// GetApplicationByID 根据ID获取应用服务
func (s *ApplicationService) GetApplicationByID(id uint) (*model.Application, error) {
	return s.appRepo.GetByID(id)
}

// ListApplicationsByRepoID 根据仓库ID获取应用服务列表
func (s *ApplicationService) ListApplicationsByRepoID(repoID uint) ([]model.ApplicationResponse, error) {
	apps, err := s.appRepo.GetApplicationsWithDeploymentCount(repoID)
	if err != nil {
		return nil, err
	}
	s.attachPublishBlockers(apps)
	return apps, nil
}

// ListAllApplications 全部应用服务（发布任务页筛选用，不按仓库过滤）
func (s *ApplicationService) ListAllApplications() ([]model.ApplicationResponse, error) {
	apps, err := s.appRepo.GetAllApplicationsWithDeploymentCount()
	if err != nil {
		return nil, err
	}
	s.attachPublishBlockers(apps)
	return apps, nil
}

// UpdateApplication 更新应用服务
func (s *ApplicationService) UpdateApplication(id uint, req *model.ApplicationRequest) (*model.Application, error) {
	// 获取现有应用服务
	existingApp, err := s.appRepo.GetByID(id)
	if err != nil {
		return nil, fmt.Errorf("应用服务不存在: %v", err)
	}

	// 验证名称唯一性（排除自己）
	var existingApp2 model.Application
	if err := s.db.Where("(c_name = ? OR e_name = ?) AND id != ?", req.CName, req.EName, id).First(&existingApp2).Error; err == nil {
		return nil, fmt.Errorf("应用服务名称已存在")
	}

	// 更新字段
	existingApp.CName = req.CName
	existingApp.EName = req.EName
	existingApp.ListenPort = req.ListenPort
	existingApp.HealthCheckType = req.HealthCheckType
	existingApp.HealthCheckURL = req.HealthCheckURL
	// 这三个是「健康检查怎么判」的条件，改动必须落库，否则打开页面还是旧值
	existingApp.HealthCheckExpectedStatus = req.HealthCheckExpectedStatus
	existingApp.HealthCheckBodyContains = req.HealthCheckBodyContains
	existingApp.HealthCheckHeaders = req.HealthCheckHeaders
	existingApp.Description = req.Description
	existingApp.ImageName = req.ImageName
	existingApp.HarborProject = req.HarborProject
	// 参数档绑定：指针语义（null = 不绑，用项目默认）
	existingApp.BuildParamTemplateID = req.BuildParamTemplateID
	existingApp.DeploymentParamTemplateID = req.DeploymentParamTemplateID

	if err := s.appRepo.Update(existingApp); err != nil {
		return nil, err
	}

	return existingApp, nil
}

// DeleteApplication 删除应用服务
func (s *ApplicationService) DeleteApplication(id uint) error {
	// 检查是否存在关联的部署配置
	var count int64
	if err := s.db.Model(&model.ApplicationDeployment{}).Where("application_id = ?", id).Count(&count).Error; err != nil {
		return err
	}

	if count > 0 {
		return fmt.Errorf("存在关联的部署配置，无法删除应用服务")
	}

	return s.appRepo.Delete(id)
}

// CreateApplicationDeployment 创建应用部署配置
func (s *ApplicationService) CreateApplicationDeployment(req *model.ApplicationDeploymentRequest, operator string) (*model.ApplicationDeployment, error) {
	// 发布源三选一；release 必须带前缀（前缀为空时发布阶段拿不到 tag）
	if err := ValidateBuildSource(req.BuildSource, req.ReleasePrefix); err != nil {
		return nil, err
	}
	if req.BuildSource != "" {
		req.BuildSource = NormalizeBuildSource(req.BuildSource)
	}
	// 新建部署配置时套用平台默认值（平台设置 → 功能开关 → feature.deploy.auto_rollback_default）。
	// 只影响「新建」：自动回滚会真的触发回滚动作，不能让一次全局开关把历史配置全改掉。
	if !req.AutoRollbackOnFailure && platformconfig.Bool(platformconfig.Key.AutoRollbackDeflt, false) {
		req.AutoRollbackOnFailure = true
	}

	// 验证应用服务是否存在
	var app model.Application
	if err := s.db.First(&app, req.ApplicationID).Error; err != nil {
		return nil, fmt.Errorf("应用服务不存在: %v", err)
	}

	// 验证环境是否存在
	var env model.Environment
	if err := s.db.First(&env, req.EnvironmentID).Error; err != nil {
		return nil, fmt.Errorf("环境不存在: %v", err)
	}

	// 验证构建模板（如果提供）
	if req.BuildTemplateID != nil {
		var buildTemplate model.BuildTemplate
		if err := s.db.First(&buildTemplate, *req.BuildTemplateID).Error; err != nil {
			return nil, fmt.Errorf("构建模板不存在: %v", err)
		}
	}

	// 验证部署模板（如果提供）
	if req.DeploymentTemplateID != nil {
		var deployTemplate model.DeploymentTemplate
		if err := s.db.First(&deployTemplate, *req.DeploymentTemplateID).Error; err != nil {
			return nil, fmt.Errorf("部署模板不存在: %v", err)
		}
	}

	// 检查环境和集群组合的唯一性
	isUnique, err := s.deployRepo.CheckUniqueDeployment(req.ApplicationID, req.EnvironmentID, nil)
	if err != nil {
		return nil, fmt.Errorf("检查唯一性失败: %v", err)
	}
	if !isUnique {
		return nil, fmt.Errorf("该环境和集群的组合已存在")
	}

	deployment := &model.ApplicationDeployment{
		ApplicationDeploymentRequest: *req,
	}

	if err := s.deployRepo.Create(deployment); err != nil {
		return nil, err
	}
	s.recordDeploymentHistory(nil, deployment, "create", operator, nil)

	// 获取完整的部署配置信息
	fullDeployment, err := s.deployRepo.GetByID(deployment.ID)
	if err != nil {
		return nil, err
	}

	response := &model.ApplicationDeployment{
		ID:                           fullDeployment.ID,
		ApplicationDeploymentRequest: *req,
		CreatedAt:                    fullDeployment.CreatedAt,
		UpdatedAt:                    fullDeployment.UpdatedAt,
		Application:                  fullDeployment.Application,
		Environment:                  fullDeployment.Environment,
		BuildTemplate:                fullDeployment.BuildTemplate,
		DeploymentTemplate:           fullDeployment.DeploymentTemplate,
	}

	return response, nil
}

// GetApplicationDeploymentByID 根据ID获取应用部署配置
func (s *ApplicationService) GetApplicationDeploymentByID(id uint) (*model.ApplicationDeployment, error) {
	return s.deployRepo.GetByID(id)
}

// ListDeploymentsByApplicationID 根据应用服务ID获取部署配置列表
func (s *ApplicationService) ListDeploymentsByApplicationID(appID uint) ([]model.ApplicationDeployment, error) {
	return s.deployRepo.ListByApplicationID(appID)
}

// ListDeploymentsByEnvironmentID 根据环境ID获取部署配置列表
func (s *ApplicationService) ListDeploymentsByEnvironmentID(envID uint) ([]model.ApplicationDeployment, error) {
	return s.deployRepo.ListByEnvironmentID(envID)
}

// CopyApplicationDeployment 把一条部署配置复制到其它环境。
//
// 为什么需要：同一应用发「开发 / 预发 / 生产」三套环境，模板、集群、命名空间
// 往往只差一点点。逐条新建意味着 4 次重复录入，也就意味着 4 次填错的机会。
//
// 已存在的环境不会覆盖，直接跳过并在返回值里告诉调用方跳了哪些——
// 静默覆盖别人的生产配置比少复制几条危险得多。
func (s *ApplicationService) CopyApplicationDeployment(id uint, targetEnvIDs []uint, operator string) (created int, skipped []uint, err error) {
	src, err := s.deployRepo.GetByID(id)
	if err != nil {
		return 0, nil, fmt.Errorf("部署配置不存在: %v", err)
	}
	if len(targetEnvIDs) == 0 {
		return 0, nil, fmt.Errorf("请至少选择一个目标环境")
	}

	// 描述里常带「开发环境：xxx」这种前缀，直接照搬会在目标环境变成错话。
	srcEnvName := ""
	if src.EnvironmentID > 0 {
		var se model.Environment
		if e := s.db.First(&se, src.EnvironmentID).Error; e == nil {
			srcEnvName = se.Name
		}
	}

	for _, envID := range targetEnvIDs {
		if envID == 0 || envID == src.EnvironmentID {
			skipped = append(skipped, envID)
			continue
		}

		var env model.Environment
		if e := s.db.First(&env, envID).Error; e != nil {
			return created, skipped, fmt.Errorf("环境不存在: %d", envID)
		}

		ok, e := s.deployRepo.CheckUniqueDeployment(src.ApplicationID, envID, nil)
		if e != nil {
			return created, skipped, fmt.Errorf("检查唯一性失败: %v", e)
		}
		if !ok {
			skipped = append(skipped, envID)
			continue
		}

		copyCfg := &model.ApplicationDeployment{
			ApplicationDeploymentRequest: model.ApplicationDeploymentRequest{
				ApplicationID:        src.ApplicationID,
				EnvironmentID:        envID,
				PlatformCredentialID: src.PlatformCredentialID,
				BuildSource:          src.BuildSource,
				ReleasePrefix:        src.ReleasePrefix,
				Description:          rewriteEnvPrefix(src.Description, srcEnvName, env.Name),
				BuildTemplateID:      src.BuildTemplateID,
				DeploymentTemplateID: src.DeploymentTemplateID,
				K8sClusterID:         src.K8sClusterID,
				K8sNamespace:         src.K8sNamespace,
				// 两个策略开关也要一起复制：漏了就等于"复制过去的配置行为和源不一样"
				HealthCheckAllPods:    src.HealthCheckAllPods,
				AutoRollbackOnFailure: src.AutoRollbackOnFailure,
			},
		}
		if e := s.deployRepo.Create(copyCfg); e != nil {
			return created, skipped, fmt.Errorf("复制到环境 %d 失败: %v", envID, e)
		}
		s.recordDeploymentHistory(nil, copyCfg, "copy", operator, nil)
		created++
	}

	return created, skipped, nil
}

// UpdateApplicationDeployment 更新应用部署配置
func (s *ApplicationService) UpdateApplicationDeployment(id uint, req *model.ApplicationDeploymentRequest, operator string) (*model.ApplicationDeployment, error) {
	if err := ValidateBuildSource(req.BuildSource, req.ReleasePrefix); err != nil {
		return nil, err
	}
	if req.BuildSource != "" {
		req.BuildSource = NormalizeBuildSource(req.BuildSource)
	}
	// 获取现有部署配置
	existingDeployment, err := s.deployRepo.GetByID(id)
	if err != nil {
		return nil, fmt.Errorf("部署配置不存在: %v", err)
	}

	// 验证环境是否存在
	if req.EnvironmentID != 0 {
		var env model.Environment
		if err := s.db.First(&env, req.EnvironmentID).Error; err != nil {
			return nil, fmt.Errorf("环境不存在: %v", err)
		}
	}

	// 验证目标平台是否存在
	//if req.Platform != 0 {
	//	var cluster model.K8SCluster
	//	if err := s.db.First(&cluster, req.Platform).Error; err != nil {
	//		return nil, fmt.Errorf("K8s集群不存在: %v", err)
	//	}
	//}

	// 验证构建模板（如果提供）
	if req.BuildTemplateID != nil {
		var buildTemplate model.BuildTemplate
		if err := s.db.First(&buildTemplate, *req.BuildTemplateID).Error; err != nil {
			return nil, fmt.Errorf("构建模板不存在: %v", err)
		}
	}

	// 验证部署模板（如果提供）
	if req.DeploymentTemplateID != nil {
		var deployTemplate model.DeploymentTemplate
		if err := s.db.First(&deployTemplate, *req.DeploymentTemplateID).Error; err != nil {
			return nil, fmt.Errorf("部署模板不存在: %v", err)
		}
	}

	// 检查环境和集群组合的唯一性（排除自己）
	appID := existingDeployment.ApplicationID
	envID := req.EnvironmentID
	if envID == 0 {
		envID = existingDeployment.EnvironmentID
	}

	isUnique, err := s.deployRepo.CheckUniqueDeployment(appID, envID, &id)
	if err != nil {
		return nil, fmt.Errorf("检查唯一性失败: %v", err)
	}
	if !isUnique {
		return nil, fmt.Errorf("该环境和集群的组合已存在")
	}

	// 留一份改动前的快照：下面会原地改 existingDeployment，不先拷就 diff 不出来
	beforeSnapshot := *existingDeployment

	// 更新字段
	if req.EnvironmentID != 0 {
		existingDeployment.EnvironmentID = req.EnvironmentID
	}

	existingDeployment.Description = req.Description
	existingDeployment.BuildTemplateID = req.BuildTemplateID
	existingDeployment.DeploymentTemplateID = req.DeploymentTemplateID
	// 这几个字段以前没被 copy：改「构建源」或「目标集群」保存后看似成功，实际没落库。
	if req.BuildSource != "" {
		existingDeployment.BuildSource = req.BuildSource
	}
	// release 前缀无条件赋值：清空表示「不再按前缀自动取 tag」
	existingDeployment.ReleasePrefix = req.ReleasePrefix
	existingDeployment.PlatformCredentialID = req.PlatformCredentialID
	existingDeployment.K8sClusterID = req.K8sClusterID
	existingDeployment.K8sNamespace = req.K8sNamespace
	// 开关必须无条件赋值：false 是合法取值（= 关掉），不能用「有值才覆盖」的写法
	existingDeployment.HealthCheckAllPods = req.HealthCheckAllPods
	existingDeployment.AutoRollbackOnFailure = req.AutoRollbackOnFailure
	// 环境级参数覆盖：空串表示清空覆盖（回到参数模板的值）
	existingDeployment.ParamsOverride = req.ParamsOverride

	if err := s.deployRepo.Update(existingDeployment); err != nil {
		return nil, err
	}

	s.recordDeploymentHistory(nil, existingDeployment, "update", operator, &beforeSnapshot)

	// 获取完整的部署配置信息
	fullDeployment, err := s.deployRepo.GetByID(existingDeployment.ID)
	if err != nil {
		return nil, err
	}

	response := &model.ApplicationDeployment{
		ID:                           fullDeployment.ID,
		ApplicationDeploymentRequest: *req,
		CreatedAt:                    fullDeployment.CreatedAt,
		UpdatedAt:                    fullDeployment.UpdatedAt,
		Application:                  fullDeployment.Application,
		Environment:                  fullDeployment.Environment,
		BuildTemplate:                fullDeployment.BuildTemplate,
		DeploymentTemplate:           fullDeployment.DeploymentTemplate,
	}

	return response, nil
}

// DeleteApplicationDeployment 删除应用部署配置（删除也留痕：谁删的、删的是哪份配置）
func (s *ApplicationService) DeleteApplicationDeployment(id uint, operator string) error {
	before, err := s.deployRepo.GetByID(id)
	if err != nil {
		return fmt.Errorf("部署配置不存在: %v", err)
	}
	if err := s.deployRepo.Delete(id); err != nil {
		return err
	}
	s.recordDeploymentHistory(nil, before, "delete", operator, nil)
	return nil
}

// rewriteEnvPrefix 把描述里的源环境名换目标环境名；没有前缀就补一句「复制自 X」。
// 不这么做的话，预发环境的配置描述会一直写着「开发环境：…」。
func rewriteEnvPrefix(desc, srcEnv, dstEnv string) string {
	if desc == "" {
		if srcEnv == "" {
			return ""
		}
		return "（复制自" + srcEnv + "）"
	}
	if srcEnv != "" {
		if strings.HasPrefix(desc, srcEnv) {
			return dstEnv + strings.TrimPrefix(desc, srcEnv)
		}
		return strings.TrimSpace(desc + "（复制自" + srcEnv + "）")
	}
	return desc
}

// attachPublishBlockers 给每个应用算出「为什么发不出去」。
//
// 只做静态字段检查（仓库有没有绑模板、应用有没有 Harbor 项目/镜像名），不解析环境——
// 环境相关的缺项（比如某环境没配部署配置）在 preflight 里看，避免列表页 N 个应用 × M 个环境地查库。
func (s *ApplicationService) attachPublishBlockers(apps []model.ApplicationResponse) {
	if len(apps) == 0 {
		return
	}
	repoIDs := make([]uint, 0, len(apps))
	for _, a := range apps {
		repoIDs = append(repoIDs, a.RepoID)
	}
	buildOK := map[uint]bool{}
	deployOK := map[uint]bool{}
	var rows []struct {
		RepoID uint
		N      int64
	}
	s.db.Table("repo_templates").Select("repo_id, count(*) as n").Where("repo_id IN ?", repoIDs).Group("repo_id").Scan(&rows)
	for _, r := range rows {
		buildOK[r.RepoID] = r.N > 0
	}
	rows = nil
	s.db.Table("repo_deployment_templates").Select("repo_id, count(*) as n").Where("repo_id IN ?", repoIDs).Group("repo_id").Scan(&rows)
	for _, r := range rows {
		deployOK[r.RepoID] = r.N > 0
	}
	// 项目上还有「默认模板」两个字段（项目详情页选的那两个）。
	// 只认 m2m 表会把这种绑法报成「未绑定」——应用列表一片红，用户以为发不出去。
	// 两处都算绑定：m2m 是旧的关联表，字段是页面在用的。
	var defaults []struct {
		ID                   uint
		BuildTemplateID      *uint
		DeploymentTemplateID *uint
	}
	s.db.Model(&model.Repo{}).
		Select("id, build_template_id, deployment_template_id").
		Where("id IN ?", repoIDs).Scan(&defaults)
	for _, d := range defaults {
		if d.BuildTemplateID != nil && *d.BuildTemplateID > 0 {
			buildOK[d.ID] = true
		}
		if d.DeploymentTemplateID != nil && *d.DeploymentTemplateID > 0 {
			deployOK[d.ID] = true
		}
	}

	for i := range apps {
		a := &apps[i]
		b := []string{}
		if !buildOK[a.RepoID] {
			b = append(b, "仓库未绑定构建模板（Jenkins 构建无从触发）")
		}
		if !deployOK[a.RepoID] {
			b = append(b, "仓库未绑定部署模板（无法生成 K8s 清单）")
		}
		if a.HarborProject == "" {
			b = append(b, "未配置 Harbor 项目")
		}
		if a.ImageName == "" {
			b = append(b, "未配置镜像名称")
		}
		a.PublishBlockers = b
	}
}
