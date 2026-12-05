package model

import (
	"github.com/ZebraOps/zebra-cicd/pkg/timeutil"
)

type ApplicationRequest struct {
	RepoID          uint   `gorm:"not null;comment:关联仓库ID" json:"repo_id"`
	CName           string `gorm:"size:255;not null;comment:中文名称" json:"c_name"`
	EName           string `gorm:"size:255;not null;comment:英文名称" json:"e_name"`
	ListenPort      int    `gorm:"comment:监听端口" json:"listen_port"`
	HealthCheckType string `gorm:"size:50;comment:健康检查类型(http/tcp/custom)" json:"health_check_type"`
	HealthCheckURL  string `gorm:"size:255;comment:健康检查URL" json:"health_check_url"`
	// 健康检查的判定条件。默认只认 2xx，但真实服务常把「503 = 还没就绪」「200 但 body 里必需有 ok」
	// 当成约定，这些用 2xx 表达不了。留空即保持旧行为。
	HealthCheckExpectedStatus string `gorm:"size:100;comment:期望状态码(如 200 / 200-299 / 200,204)" json:"health_check_expected_status"`
	HealthCheckBodyContains   string `gorm:"size:255;comment:响应体需包含的字符串" json:"health_check_body_contains"`
	HealthCheckHeaders        string `gorm:"type:text;comment:健康检查请求头(每行 Key: Value)" json:"health_check_headers"`
	Description               string `gorm:"type:text;comment:描述" json:"description"`
	// 发布时用到的镜像信息。之前它们在「创建发布任务」表单里靠人手填，
	// 每个应用其实固定不变——放到应用上，发布时自动带出，才不会填错。
	ImageName     string `gorm:"size:255;comment:镜像名称" json:"image_name"`
	HarborProject string `gorm:"size:255;comment:Harbor项目" json:"harbor_project"`
	// 应用级参数模板：覆盖项目默认（参数模板见 param_templates）
	BuildParamTemplateID      *uint `gorm:"comment:构建参数模板" json:"build_param_template_id"`
	DeploymentParamTemplateID *uint `gorm:"comment:部署参数模板" json:"deployment_param_template_id"`
}

type ApplicationResponse struct {
	ID                        uint   `gorm:"primaryKey" json:"id"`
	RepoID                    uint   `gorm:"not null;comment:关联仓库ID" json:"repo_id"`
	CName                     string `gorm:"size:255;not null;comment:中文名称" json:"c_name"`
	EName                     string `gorm:"size:255;not null;comment:英文名称" json:"e_name"`
	ListenPort                int    `gorm:"comment:监听端口" json:"listen_port"`
	HealthCheckType           string `gorm:"size:50;comment:健康检查类型(http/tcp/custom)" json:"health_check_type"`
	HealthCheckURL            string `gorm:"size:255;comment:健康检查URL" json:"health_check_url"`
	HealthCheckExpectedStatus string `gorm:"size:100;comment:期望状态码" json:"health_check_expected_status"`
	HealthCheckBodyContains   string `gorm:"size:255;comment:响应体需包含的字符串" json:"health_check_body_contains"`
	HealthCheckHeaders        string `gorm:"type:text;comment:健康检查请求头" json:"health_check_headers"`
	Description               string `gorm:"type:text;comment:描述" json:"description"`
	ImageName                 string `gorm:"size:255;comment:镜像名称" json:"image_name"`
	HarborProject             string `gorm:"size:255;comment:Harbor项目" json:"harbor_project"`
	// 应用级参数模板：覆盖项目默认
	BuildParamTemplateID      *uint             `gorm:"comment:构建参数模板" json:"build_param_template_id"`
	DeploymentParamTemplateID *uint             `gorm:"comment:部署参数模板" json:"deployment_param_template_id"`
	CreatedAt                 timeutil.JSONTime `gorm:"comment:创建时间" json:"created_at"`
	UpdatedAt                 timeutil.JSONTime `gorm:"comment:更新时间" json:"updated_at"`
	DeploymentCount           int64             `json:"deployment_count"` // 部署配置数量
	// PublishBlockers 发布前置阻断项（仓库没模板 / 没 Harbor 项目 / 没镜像名）。
	// 列表直接给出，用户在点「发布」之前就能看到为什么发不出去。
	PublishBlockers []string `gorm:"-" json:"publish_blockers"`
}

// Application 应用服务表
type Application struct {
	ID uint `gorm:"primaryKey" json:"id"`
	ApplicationRequest
	CreatedAt timeutil.JSONTime `gorm:"comment:创建时间" json:"created_at"`
	UpdatedAt timeutil.JSONTime `gorm:"comment:更新时间" json:"updated_at"`

	// 修正外键关系定义
	Repo        *Repo                   `gorm:"foreignKey:RepoID;references:ID" json:"repo,omitempty"`
	Deployments []ApplicationDeployment `gorm:"foreignKey:ApplicationID" json:"deployments,omitempty"`
}

// ApplicationDeploymentHistory 部署配置的变更历史。
//
// 故意不建外键、也不在 ApplicationDeployment 上挂关联：变更历史的用途是
// 「配置被删了以后还能查到是谁删的」，加了 FK 反而删不掉（实测并删一次就撞
// fk_application_deployments_histories）。查询走 service 里的显式 where。
//
// 模板早就有历史表，部署配置一直没有——于是「谁把生产的模板/集群换了」查不到。
// snapshot 存改动后的完整配置，排查时不用再翻 git。
type ApplicationDeploymentHistory struct {
	ID                      uint              `gorm:"primaryKey" json:"id"`
	ApplicationDeploymentID uint              `gorm:"index;comment:部署配置ID" json:"application_deployment_id"`
	ApplicationID           uint              `gorm:"index;comment:应用ID" json:"application_id"`
	EnvironmentID           uint              `gorm:"index;comment:环境ID" json:"environment_id"`
	Action                  string            `gorm:"size:20;comment:动作(create/update/copy/delete)" json:"action"`
	Operator                string            `gorm:"size:100;comment:操作人" json:"operator"`
	Summary                 string            `gorm:"type:text;comment:改了哪些字段（人能看懂的摘要）" json:"summary"`
	Snapshot                string            `gorm:"type:text;comment:改动后的配置快照(JSON)" json:"snapshot"`
	CreatedAt               timeutil.JSONTime `gorm:"comment:创建时间" json:"created_at"`
}

type ApplicationDeploymentRequest struct {
	ApplicationID        uint   `gorm:"not null;comment:应用服务ID" json:"application_id"`
	EnvironmentID        uint   `gorm:"not null;comment:环境ID" json:"environment_id"`
	PlatformCredentialID *uint  `gorm:"comment:平台凭据ID" json:"platform_credential_id"`
	// 发布源三选一：tag（手选标签）/ branch（手选分支）/ release（按前缀自动取最新 tag）
	BuildSource          string `gorm:"size:50;default:'tag';comment:构建源(tag/branch/release)" json:"build_source"`
	// ReleasePrefix 只在 build_source=release 时有意义：如 "v1." → 取 v1. 开头里最新的那个 tag
	ReleasePrefix        string `gorm:"size:100;comment:release 源匹配的 tag 前缀" json:"release_prefix"`
	Description          string `gorm:"type:text;comment:描述" json:"description"`
	BuildTemplateID      *uint  `gorm:"comment:构建模板ID" json:"build_template_id"`
	DeploymentTemplateID *uint  `gorm:"comment:部署模板ID" json:"deployment_template_id"`
	// 部署目标：同一应用在不同环境发到不同集群/命名空间，是运维常态，
	// 所以这两个必须跟着「应用 × 环境」走，不能每次发布临时手选。
	K8sClusterID *uint  `gorm:"comment:K8s集群ID" json:"k8s_cluster_id"`
	K8sNamespace string `gorm:"size:100;comment:目标命名空间（留空用集群默认）" json:"k8s_namespace"`

	// 两个可选的发布策略，默认关闭：默认行为简单可预期，需要的人自己打开。
	// HealthCheckAllPods：健康检查巡所有 Ready Pod（默认只探一个，快）
	// AutoRollbackOnFailure：部署阶段失败时自动回滚到上一个成功版本
	HealthCheckAllPods    bool `gorm:"default:false;comment:健康检查覆盖全部Pod" json:"health_check_all_pods"`
	AutoRollbackOnFailure bool `gorm:"default:false;comment:部署失败自动回滚" json:"auto_rollback_on_failure"`
	// ParamsOverride 环境级参数覆盖（JSON 对象）：生产提资源、改副本数时只写要改的键，
	// 不用为每个环境复制一套参数模板。
	ParamsOverride string `gorm:"type:text;comment:环境级参数覆盖JSON" json:"params_override"`
}

type ApplicationDeploymentResponse struct {
	ID uint `gorm:"primaryKey" json:"id"`
	ApplicationDeploymentRequest
	CreatedAt timeutil.JSONTime `gorm:"comment:创建时间" json:"created_at"`
	UpdatedAt timeutil.JSONTime `gorm:"comment:更新时间" json:"updated_at"`
	//Application        *Application        `gorm:"foreignKey:ApplicationID" json:"application,omitempty"`
	//Environment        *Environment        `gorm:"foreignKey:EnvironmentID" json:"environment,omitempty"`
	//K8sCluster         *K8SCluster         `gorm:"foreignKey:K8sClusterID" json:"k8s_cluster,omitempty"`
	//BuildTemplate      *BuildTemplate      `gorm:"foreignKey:BuildTemplateID" json:"build_template,omitempty"`
	//DeploymentTemplate *DeploymentTemplate `gorm:"foreignKey:DeploymentTemplateID" json:"deployment_template,omitempty"`
}

// ApplicationDeployment 应用部署配置表
type ApplicationDeployment struct {
	ID uint `gorm:"primaryKey" json:"id"`
	ApplicationDeploymentRequest
	CreatedAt timeutil.JSONTime `gorm:"comment:创建时间" json:"created_at"`
	UpdatedAt timeutil.JSONTime `gorm:"comment:更新时间" json:"updated_at"`

	// 关联关系
	Application        *Application        `gorm:"foreignKey:ApplicationID" json:"application,omitempty"`
	Environment        *Environment        `gorm:"foreignKey:EnvironmentID" json:"environment,omitempty"`
	BuildTemplate      *BuildTemplate      `gorm:"foreignKey:BuildTemplateID" json:"build_template,omitempty"`
	DeploymentTemplate *DeploymentTemplate `gorm:"foreignKey:DeploymentTemplateID" json:"deployment_template,omitempty"`
}
