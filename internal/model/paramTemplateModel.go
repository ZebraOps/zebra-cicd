package model

import "github.com/ZebraOps/zebra-cicd/pkg/timeutil"

// ParamItem 参数模板里的一项。
//
// 参数模板 = 一组可复用的键值（资源档、构建参数都是它），
// 模板本体（构建/部署）只写占位符，具体数值放在这里，避免一套模板复制 N 份。
type ParamItem struct {
	Key         string   `json:"key"`                   // 占位符名，如 REPLICAS
	Label       string   `json:"label"`                 // 中文说明
	Type        string   `json:"type"`                  // string / number / bool
	Default     string   `json:"default"`               // 默认值（渲染时的值）
	Required    bool     `json:"required"`              // 必填（没值就阻断发布）
	Enum        []string `json:"enum,omitempty"`        // 可选值（UI 下拉）
	Description string   `json:"description,omitempty"` // 给使用者看的解释
}

// ParamTemplate 参数模板（kind: build / deployment）
type ParamTemplate struct {
	ID          uint   `gorm:"primaryKey" json:"id"`
	Name        string `gorm:"size:255;not null;comment:参数模板名" json:"name"`
	Kind        string `gorm:"size:20;not null;index;comment:build/deployment" json:"kind"`
	Description string `gorm:"type:text;comment:说明" json:"description"`
	// ItemsJSON 存 JSON 数组：用 text 而不是 jsonb，SQLite（测试）也能跑
	ItemsJSON string            `gorm:"type:text;comment:参数项JSON" json:"-"`
	Creator   string            `gorm:"size:100" json:"creator"`
	Updater   string            `gorm:"size:100" json:"updater"`
	CreatedAt timeutil.JSONTime `json:"created_at"`
	UpdatedAt timeutil.JSONTime `json:"updated_at"`
}

func (ParamTemplate) TableName() string { return "param_templates" }
