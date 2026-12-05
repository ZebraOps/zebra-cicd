package model

import "github.com/ZebraOps/zebra-cicd/pkg/timeutil"

// ImageRepository 表示通用的镜像仓库信息
type ImageRepository struct {
	ID   uint   `gorm:"primaryKey" json:"id"`
	Name string `gorm:"size:255;uniqueIndex;not null;comment:仓库名称" json:"name"`
	URL  string `gorm:"size:255;not null;comment:仓库地址" json:"url"`
	// PullURL 集群内可达地址（部署清单里用的 registry）。
	// 推送地址常是宿主机 IP 或网关域名，集群里的 Pod 未必能解析，必须分开配。
	// 留空表示和 URL 一致。
	PullURL string `gorm:"size:255;comment:集群拉取地址" json:"pull_url"`
	// PushURL 构建机 docker push 用的地址（Jenkins 里常是 localhost:5000）。
	// 留空表示和 URL 一致。
	PushURL  string `gorm:"size:255;comment:构建推送地址" json:"push_url"`
	Username string `gorm:"size:100;comment:用户名" json:"username"`
	Password string `gorm:"type:text;comment:密码" json:"password"`
	// HasCredential 只回「有没有配密码」，密码本身永不回显
	HasCredential bool              `gorm:"-" json:"has_credential"`
	Description   string            `gorm:"type:text;comment:描述" json:"description"`
	CreatedAt     timeutil.JSONTime `gorm:"comment:创建时间" json:"created_at"`
	UpdatedAt     timeutil.JSONTime `gorm:"comment:更新时间" json:"updated_at"`
}

// TableName 指定表名
func (ImageRepository) TableName() string {
	return "image_repositories"
}
