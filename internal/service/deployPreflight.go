package service

import (
	"fmt"

	"github.com/ZebraOps/zebra-cicd/internal/model"
	"github.com/ZebraOps/zebra-cicd/pkg/log"
)

// DeployPreflight 是「选一个应用 + 一个环境」之后解析出来的发布参数。
//
// 为什么要有它：发布任务表单原来有 9 个字段全靠手填（Jenkins 任务名、Harbor 项目、
// 镜像名、模板……）。这些其实是「应用的固有属性 + 环境相关的部署配置」，
// 手填只会填错。这个结构把「该发什么」集中解析一次，表单只展示、不猜。
type DeployPreflight struct {
	ApplicationID   uint   `json:"application_id"`
	ApplicationName string `json:"application_name"`
	RepoID          uint   `json:"repo_id"`
	RepoName        string `json:"repo_name"`
	EnvID           uint   `json:"env_id"`
	EnvName         string `json:"env_name"`

	// ConfigID=0 表示这个应用在这个环境下还没配部署配置
	ConfigID    uint   `json:"config_id"`
	BuildSource string `json:"build_source"`
	// ReleasePrefix 只在 build_source=release 时非空：发布时按它自动取最新 tag
	ReleasePrefix string `json:"release_prefix"`

	BuildTemplateID   uint   `json:"build_template_id"`
	BuildTemplateName string `json:"build_template_name"`
	JenkinsJobName    string `json:"jenkins_job_name"`

	DeploymentTemplateID   uint   `json:"deployment_template_id"`
	DeploymentTemplateName string `json:"deployment_template_name"`

	// 部署目标（来自部署配置；表单里可以覆盖）
	K8sClusterID   uint   `json:"k8s_cluster_id"`
	K8sClusterName string `json:"k8s_cluster_name"`
	K8sNamespace   string `json:"k8s_namespace"`

	HarborProject  string `json:"harbor_project"`
	ImageName      string `json:"image_name"`
	DeploymentName string `json:"deployment_name"`

	// Ready=false 时 Blockers 里一定有内容，前端据此禁止提交
	Ready    bool     `json:"ready"`
	Blockers []string `json:"blockers"` // 阻断项：不补齐就发不出去
	Warnings []string `json:"warnings"` // 提示项：能发，但要让用户知道用的是回退策略
}

// repoLabel 用于拼错误信息：repo.ID 取不到时退回任务上的 ProjectID，
// 免得给用户看「repo 0」这种没法排查的编号。
func repoLabel(repo model.Repo, task *model.DeployTask) uint {
	if repo.ID > 0 {
		return repo.ID
	}
	return task.ProjectID
}

// deployConfigFor 取「应用 × 环境」的部署配置，没有则返回 nil
func (s *DeployService) deployConfigFor(appID, envID uint) *model.ApplicationDeployment {
	var cfg model.ApplicationDeployment
	err := s.db.Where("application_id = ? AND environment_id = ?", appID, envID).First(&cfg).Error
	if err != nil {
		return nil
	}
	return &cfg
}

// buildTemplateForTask 选构建模板：优先用部署配置里指定的，没配才回退仓库第一个。
//
// 回退是为了兼容老数据；但会在 preflight 里给出警告，让用户知道自己在用「默认值」。
func (s *DeployService) buildTemplateForTask(task *model.DeployTask, repo model.Repo) (*model.BuildTemplate, error) {
	if cfg := s.deployConfigFor(task.ProjectID, task.EnvID); cfg != nil && cfg.BuildTemplateID != nil && *cfg.BuildTemplateID > 0 {
		var bt model.BuildTemplate
		if err := s.db.First(&bt, *cfg.BuildTemplateID).Error; err == nil {
			return &bt, nil
		}
		log.S().Warnf("Task %d: 部署配置 %d 指定的构建模板 %d 不存在，回退仓库第一个模板",
			task.ID, cfg.ID, *cfg.BuildTemplateID)
	}
	if len(repo.Templates) == 0 {
		return nil, fmt.Errorf("no build template found for repo %d", repoLabel(repo, task))
	}
	return repo.Templates[0], nil
}

// deploymentTemplateForTask 选部署模板：优先部署配置，其次仓库第一个。
func (s *DeployService) deploymentTemplateForTask(task *model.DeployTask, repo model.Repo) (*model.DeploymentTemplate, error) {
	if cfg := s.deployConfigFor(task.ProjectID, task.EnvID); cfg != nil && cfg.DeploymentTemplateID != nil && *cfg.DeploymentTemplateID > 0 {
		var dt model.DeploymentTemplate
		if err := s.db.First(&dt, *cfg.DeploymentTemplateID).Error; err == nil {
			return &dt, nil
		}
		log.S().Warnf("Task %d: 部署配置 %d 指定的部署模板 %d 不存在，回退仓库第一个模板",
			task.ID, cfg.ID, *cfg.DeploymentTemplateID)
	}
	if len(repo.DeploymentTemplates) == 0 {
		return nil, fmt.Errorf("no deployment template found for repo %d", repoLabel(repo, task))
	}
	return repo.DeploymentTemplates[0], nil
}

// ResolvePreflight 解析「应用 + 环境 → 发布参数」，并把缺失项写进 Warnings。
func (s *DeployService) ResolvePreflight(appID, envID uint) (*DeployPreflight, error) {
	var app model.Application
	if err := s.db.First(&app, appID).Error; err != nil {
		return nil, fmt.Errorf("应用不存在: %w", err)
	}

	pre := &DeployPreflight{
		ApplicationID:   app.ID,
		ApplicationName: fmt.Sprintf("%s（%s）", app.CName, app.EName),
		RepoID:          app.RepoID,
		EnvID:           envID,
		HarborProject:   app.HarborProject,
		ImageName:       app.ImageName,
		DeploymentName:  app.EName,
		Blockers:        []string{},
		Warnings:        []string{},
	}

	var repo model.Repo
	if err := s.db.Preload("Templates").Preload("DeploymentTemplates").First(&repo, app.RepoID).Error; err != nil {
		pre.Blockers = append(pre.Blockers, "应用没有关联到有效仓库，无法发布")
		return pre, nil
	}
	pre.RepoName = fmt.Sprintf("%s（%s）", repo.CName, repo.EName)

	var env model.Environment
	if err := s.db.First(&env, envID).Error; err == nil {
		pre.EnvName = env.Name
	} else {
		pre.Blockers = append(pre.Blockers, "环境不存在")
	}

	cfg := s.deployConfigFor(appID, envID)
	if cfg == nil {
		pre.Warnings = append(pre.Warnings,
			fmt.Sprintf("这个应用在「%s」下还没有部署配置：将回退使用仓库的第一个构建/部署模板", pre.EnvName))
	} else {
		pre.ConfigID = cfg.ID
		pre.BuildSource = cfg.BuildSource
		pre.ReleasePrefix = cfg.ReleasePrefix
		pre.K8sNamespace = cfg.K8sNamespace
		if cfg.K8sClusterID != nil && *cfg.K8sClusterID > 0 {
			pre.K8sClusterID = *cfg.K8sClusterID
			var cluster model.K8SCluster
			if err := s.db.First(&cluster, *cfg.K8sClusterID).Error; err == nil {
				name := cluster.Name
				if cluster.Environment != "" {
					name = cluster.Name + " [" + cluster.Environment + "]"
				}
				pre.K8sClusterName = name
			} else {
				pre.Blockers = append(pre.Blockers,
					fmt.Sprintf("部署配置指定的 K8s 集群（ID %d）不存在，请重新选择", *cfg.K8sClusterID))
			}
		} else {
			pre.Warnings = append(pre.Warnings, "部署配置没有指定 K8s 集群，发布时需要手动选择")
		}
	}

	// 构建模板 / Jenkins 任务名
	bt, err := s.buildTemplateForTask(&model.DeployTask{ProjectID: appID, EnvID: envID}, repo)
	if err != nil {
		pre.Blockers = append(pre.Blockers, "仓库没有可用的构建模板，无法触发 Jenkins")
	} else {
		pre.BuildTemplateID = bt.ID
		pre.BuildTemplateName = bt.Name
		// Jenkins 任务名取自构建模板名：pipeline 就是用模板名去创建/触发的
		pre.JenkinsJobName = bt.Name
	}

	// 部署模板
	dt, err := s.deploymentTemplateForTask(&model.DeployTask{ProjectID: appID, EnvID: envID}, repo)
	if err != nil {
		pre.Blockers = append(pre.Blockers, "仓库没有可用的部署模板，无法部署到 K8s")
	} else {
		pre.DeploymentTemplateID = dt.ID
		pre.DeploymentTemplateName = dt.Name
	}

	// 镜像信息：应用上没填就发不出去（不再让用户手填，避免和实际推送的镜像对不上）
	if pre.HarborProject == "" {
		pre.Blockers = append(pre.Blockers, "应用没有配置 Harbor 项目，请先在「应用管理」里补上")
	}
	if pre.ImageName == "" {
		pre.Blockers = append(pre.Blockers, "应用没有配置镜像名称，请先在「应用管理」里补上")
	}

	pre.Ready = len(pre.Blockers) == 0
	return pre, nil
}
