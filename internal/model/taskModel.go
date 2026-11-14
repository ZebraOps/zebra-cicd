package model

import "time"

type DeployTask struct {
	ID        uint   `gorm:"primaryKey" json:"id"`
	ProjectID uint   `gorm:"comment:项目ID" json:"project_id"`
	EnvID     uint   `gorm:"comment:环境ID" json:"env_id"`
	GitRef    string `gorm:"size:255;comment:Git引用（分支/标签）" json:"git_ref"`
	ImageTag  string `gorm:"size:255;comment:镜像标签" json:"image_tag"`
	// ImageDigest 是权威的镜像标识：按 digest 部署，避免「同名 tag 被重推」导致跑的不是发布的那份代码
	ImageDigest string    `gorm:"size:128;comment:镜像digest（按 digest 部署）" json:"image_digest"`
	Status      string    `gorm:"size:50;index;comment:部署状态" json:"status"` // PENDING, BUILDING, PUSHING, DEPLOYING, SUCCESS, FAILED
	LogPath     string    `gorm:"type:text;comment:日志路径" json:"log_path"`
	StartedAt   time.Time `json:"started_at"`
	FinishedAt  time.Time `json:"finished_at"`
	CreatedAt   time.Time `json:"created_at"`
	UpdatedAt   time.Time `json:"updated_at"`

	// 新增字段
	K8sClusterID   uint   `gorm:"comment:K8s集群ID" json:"k8s_cluster_id"`
	K8sNamespace   string `gorm:"size:100;comment:K8s命名空间" json:"k8s_namespace"`
	JenkinsJobName string `gorm:"size:255;comment:Jenkins任务名称" json:"jenkins_job_name"`
	HarborProject  string `gorm:"size:255;comment:Harbor项目" json:"harbor_project"`
	ImageName      string `gorm:"size:255;comment:镜像名称" json:"image_name"`
	DeploymentName string `gorm:"size:255;comment:部署名称" json:"deployment_name"`

	// Message 是最近一次状态迁移的说明（失败原因、构建结果等）。
	// 之前这些信息只写进日志和 Asynq 的 LastErr，页面上完全看不到，
	// 用户只能看到「失败」两个字，不知道该去查 Jenkins、Harbor 还是 K8s。
	Message string `gorm:"type:text;comment:最近一次状态说明（失败原因）" json:"message"`

	// Operator 发起人（网关注入的 X-User-Name）。回滚任务记 "system(auto-rollback)"。
	// 出事时第一个要问的就是"谁发的"，之前这个信息只能靠 Jenkins 日志倒推。
	Operator string `gorm:"size:100;comment:发起人" json:"operator"`

	// Changes 记录这次部署实际改动了哪些 K8s 资源（JSON 数组）。
	// 用户问「这次发了什么」时，光看状态 SUCCESS 没有意义。
	Changes string `gorm:"type:text;comment:部署改动的资源(JSON)" json:"changes"`

	// RollbackFrom 非 0 表示这是一次回滚，值是「回到的那个任务」的 id。
	RollbackFrom uint `gorm:"index;comment:回滚来源任务ID" json:"rollback_from"`

	// SkipBuild 为 true 时不触发 Jenkins：回滚复用已构建好的镜像。
	SkipBuild bool `gorm:"comment:跳过构建(回滚)" json:"skip_build"`

	// BatchID / BatchSeq：批量发布。同一次批量发布的多条任务共用一个 batch_id，
	// 按 batch_seq 串行执行——一个成功才发下一个，避免同时把集群打满、
	// 也避免失败后不知道该停在哪。
	BatchID        string `gorm:"size:36;index;comment:批量发布批次ID" json:"batch_id"`
	BatchSeq       int    `gorm:"comment:批次内序号(从1开始)" json:"batch_seq"`
	BatchOnFailure string `gorm:"size:20;comment:批次失败策略(stop/continue)" json:"batch_on_failure"`

	// BuildParams / DeployParams 是这条任务实际生效的参数快照（JSON 对象）。
	// 之前详情只有状态和镜像，用户想知道「这次几副本、探针多少秒」只能去翻模板；
	// 参数模板以后被改掉，历史任务也还能看出当时到底用了什么。
	BuildParams  string `gorm:"type:jsonb;comment:构建参数快照(JSON)" json:"build_params"`
	DeployParams string `gorm:"type:jsonb;comment:部署参数快照(JSON)" json:"deploy_params"`

	// JenkinsBuildNumber 记录本次发布会话对应的 Jenkins 构建号。
	// 没有它就没法去 Jenkins 取 console 日志，页面上的「构建日志」也打不开。
	JenkinsBuildNumber int `gorm:"comment:Jenkins构建号" json:"jenkins_build_number"`
}
