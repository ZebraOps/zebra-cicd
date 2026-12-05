package model

import "github.com/ZebraOps/zebra-cicd/pkg/timeutil"

// GitServer 代码仓库服务（GitLab / GitHub / Gitee / Gitea…）。
//
// 和 Repo（项目）不是一回事：Repo 是"某个仓库"，GitServer 是"仓库所在的站点 + 凭证"。
// 一个站点下可以有几十个仓库，凭据只需要配一次。
//
// DeployType 区分本地（自建/内网，常配自签证书）和云上（公网 SaaS）。
// Token 只在写入时收，读取一律打码——列表接口返回 HasToken 让前端知道配没配。
type GitServer struct {
	ID         uint   `gorm:"primaryKey" json:"id"`
	Name       string `gorm:"size:255;uniqueIndex;not null;comment:显示名称" json:"name"`
	DeployType string `gorm:"size:20;not null;default:'cloud';comment:部署形态(local/cloud)" json:"deploy_type"`
	Platform   string `gorm:"size:20;not null;comment:平台(gitlab/github/gitee/gitea/other)" json:"platform"`

	// APIURL 是调接口用的基址：GitLab 填 https://gitlab.example.com，
	// GitHub 填 https://api.github.com（留空按官方地址补）。
	APIURL string `gorm:"size:255;not null;comment:API 地址" json:"api_url"`
	WebURL string `gorm:"size:255;comment:网页地址（点进去看仓库用）" json:"web_url"`

	Username      string `gorm:"size:100;comment:账号（部分平台需要）" json:"username"`
	Token         string `gorm:"type:text;comment:访问令牌（只写不读）" json:"token,omitempty"`
	DefaultBranch string `gorm:"size:100;default:'main';comment:默认分支" json:"default_branch"`

	// 自建站点常见自签证书，允许显式跳过校验；云上默认不跳过。
	InsecureSkipVerify bool   `gorm:"default:false;comment:跳过 TLS 证书校验" json:"insecure_skip_verify"`
	Description        string `gorm:"type:text;comment:描述" json:"description"`
	Status             string `gorm:"size:20;default:'active';comment:状态" json:"status"`

	// 最近一次连通性测试的结果：放在配置页上，谁都能一眼看出"这台还通不通"
	LastTestAt  timeutil.JSONTime `gorm:"comment:最近测试时间" json:"last_test_at"`
	LastTestOK  bool              `gorm:"default:false;comment:最近测试是否通过" json:"last_test_ok"`
	LastTestMsg string            `gorm:"type:text;comment:最近测试说明" json:"last_test_msg"`

	CreatedAt timeutil.JSONTime `gorm:"comment:创建时间" json:"created_at"`
	UpdatedAt timeutil.JSONTime `gorm:"comment:更新时间" json:"updated_at"`
}

// TableName 指定表名
func (GitServer) TableName() string {
	return "git_servers"
}

// GitServerView 列表/详情返回的结构：token 永远不出库
type GitServerView struct {
	GitServer
	Token    string `json:"token"`
	HasToken bool   `json:"has_token"`
}

// ToView 生成对外结构（token 置空，只留"是否配置"）
func (g GitServer) ToView() GitServerView {
	has := g.Token != ""
	g.Token = ""
	return GitServerView{GitServer: g, Token: "", HasToken: has}
}
