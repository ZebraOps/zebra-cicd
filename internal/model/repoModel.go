package model

import (
	"github.com/ZebraOps/ZebraCICD/pkg/timeutil"
)

type RepoResp struct {
	ID             uint   `json:"id"`
	RepoNumber     string `json:"repo_number"`
	CName          string `json:"c_name"`
	EName          string `json:"e_name"`
	RepoURL        string `json:"repo_url"`
	RepoSSHURL     string `json:"repo_ssh_url"`
	RepoManager    string `json:"repo_manager"`
	RepoDepartment string `json:"repo_department"`
	RepoLanguage   string `json:"repo_language"`
	RepoDesc       string `json:"repo_desc"`
	RepoDeployType string `json:"repo_deploy_type"`
	RepoBuildPath  string `json:"repo_build_path"`
	Platform       string `gorm:"size:100;default:'k8s';comment:部署平台(k8s/linux)" json:"platform"`
	// 来源站点：从哪个 Git 站点同步来的（配置管理 → 代码仓库）。
	// ExternalID 是站点内的项目 ID，同步时用它认领，避免重复建。
	GitServerID uint `gorm:"index;comment:来源Git站点ID" json:"git_server_id"`
	ExternalID  int  `gorm:"index;comment:站点内项目ID" json:"external_id"`
	// ExternalPath 项目在站点里的完整路径（owner/repo）。GitHub/Gitee 的分支接口只认路径
	ExternalPath string `gorm:"size:255;index;comment:站点内项目路径" json:"external_path"`
	// GitServerName/GitServerPlatform 是列表展示「这个仓库从哪同步来的」用的，不进表。
	GitServerName     string            `gorm:"-" json:"git_server_name"`
	GitServerPlatform string            `gorm:"-" json:"git_server_platform"`
	DefaultBranch     string            `gorm:"size:100;comment:默认分支" json:"default_branch"`
	CreatedAt         timeutil.JSONTime `json:"created_at"`
	UpdatedAt         timeutil.JSONTime `json:"updated_at"`
}
type Repo struct {
	ID             uint   `gorm:"primaryKey" json:"id"`
	RepoNumber     string `gorm:"type:text;comment:仓库编号" json:"repo_number"`
	CName          string `gorm:"size:255;uniqueIndex;not null;comment:中文名称" json:"c_name"`
	EName          string `gorm:"size:255;uniqueIndex;not null;comment:英文名称" json:"e_name"`
	RepoURL        string `gorm:"type:text;comment:HTTP地址" json:"repo_url"`
	RepoSSHURL     string `gorm:"type:text;comment:SSH地址" json:"repo_ssh_url"`
	RepoManager    string `gorm:"type:text;comment:责任人" json:"repo_manager"`
	RepoDepartment string `gorm:"type:text;comment:归属部门" json:"repo_department"`
	RepoLanguage   string `gorm:"type:text;comment:开发语言" json:"repo_language"`
	RepoDesc       string `gorm:"type:text;comment:描述" json:"repo_desc"`
	RepoDeployType string `gorm:"type:text;comment:部署类型" json:"repo_deploy_type"`
	RepoBuildPath  string `gorm:"type:text;comment:构建路径" json:"repo_build_path"`
	Platform       string `gorm:"size:100;default:'k8s';comment:部署平台(k8s/linux)" json:"platform"`
	// 来源站点：从哪个 Git 站点同步来的（配置管理 → 代码仓库）。
	// ExternalID 是站点内的项目 ID，同步时用它认领，避免重复建。
	GitServerID uint `gorm:"index;comment:来源Git站点ID" json:"git_server_id"`
	ExternalID  int  `gorm:"index;comment:站点内项目ID" json:"external_id"`
	// ExternalPath 项目在站点里的完整路径（owner/repo）。GitHub/Gitee 的分支接口只认路径
	ExternalPath  string            `gorm:"size:255;index;comment:站点内项目路径" json:"external_path"`
	DefaultBranch string            `gorm:"size:100;comment:默认分支" json:"default_branch"`
	CreatedAt     timeutil.JSONTime `gorm:"type:timestamp;comment:创建时间" json:"created_at"`
	UpdatedAt     timeutil.JSONTime `gorm:"type:timestamp;comment:更新时间" json:"updated_at"`

	// 添加与构建模板的多对多关联关系
	Templates []*BuildTemplate `gorm:"many2many:repo_templates;" json:"templates,omitempty"`

	Applications []*Application `gorm:"foreignKey:RepoID" json:"applications,omitempty"`

	// 添加与部署模板的多对多关联关系
	DeploymentTemplates []*DeploymentTemplate `gorm:"many2many:repo_deployment_templates;" json:"deployment_templates,omitempty"`
}
