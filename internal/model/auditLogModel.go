package model

import "time"

// AuditLog 高危操作审计。
//
// 为什么单独建表而不是复用 DeployTaskEvent：
//   - 部署事件挂在任务上，而进容器、上传文件、批量命令这些动作根本没有任务；
//   - 审计要按「人 / 时间 / 目标」三向查，塞进任务时间线里查不出来；
//   - 审计是只追加的合规记录，删任务不能连带删掉。
type AuditLog struct {
	ID         uint      `gorm:"primaryKey" json:"id"`
	User       string    `gorm:"size:100;index;comment:操作人" json:"user"`
	Action     string    `gorm:"size:60;index;comment:动作类型" json:"action"`
	TargetKind string    `gorm:"size:40;comment:目标类型 pod/container/node/cluster" json:"target_kind"`
	Target     string    `gorm:"size:255;comment:目标标识" json:"target"`
	ClusterID  uint      `gorm:"index;comment:集群ID" json:"cluster_id"`
	ServerID   uint      `gorm:"index;comment:节点ID" json:"server_id"`
	Namespace  string    `gorm:"size:100" json:"namespace"`
	Detail     string    `gorm:"type:text;comment:细节/命令/路径" json:"detail"`
	Result     string    `gorm:"size:20;comment:success/failed" json:"result"`
	ClientIP   string    `gorm:"size:60" json:"client_ip"`
	CreatedAt  time.Time `gorm:"index" json:"created_at"`
}
