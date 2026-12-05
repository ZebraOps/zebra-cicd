package types

import (
	"net/http"
	"os"
	"sync"

	"github.com/ZebraOps/zebra-cicd/pkg/timeutil"
	"github.com/gin-gonic/gin"
)

// Response 统一API响应结构
type Response struct {
	Code    int         `json:"code"`
	Message string      `json:"message"`
	Data    interface{} `json:"data,omitempty"`
}

// PageResponse 分页响应结构
type PageResponse struct {
	Total   int64       `json:"total"`
	Records interface{} `json:"records"`
}

// Success 成功响应
func Success(c *gin.Context, data interface{}) {
	c.JSON(http.StatusOK, Response{
		Code:    200,
		Message: "success",
		Data:    data,
	})
}

// PageSuccess 分页成功响应
func PageSuccess(c *gin.Context, total int64, records interface{}) {
	c.JSON(http.StatusOK, Response{
		Code:    200,
		Message: "success",
		Data: PageResponse{
			Total:   total,
			Records: records,
		},
	})
}

// Error 错误响应
//
// HTTP 状态码与业务码保持一致：以前无论什么错都返回 HTTP 200 + body.code，
// 结果是「资源不存在」和「请求成功」在传输层长得一模一样 —— 网关的 4xx/5xx 统计
// 永远是 0、监控看不见错误、规则也只能靠 body.code 兜。378 个调用点都传的是
// 标准 http.StatusXxx，所以在这里统一改一处即可。
//
// 回滚开关：ZEBRA_LEGACY_ERROR_STATUS=1 时退回「HTTP 200 + body.code」的老行为。
func Error(c *gin.Context, code int, message string) {
	status := code
	if status < 400 || status > 599 {
		status = http.StatusBadRequest
	}
	if legacyErrorStatus() {
		status = http.StatusOK
	}
	c.JSON(status, Response{
		Code:    code,
		Message: message,
	})
}

var legacyOnce sync.Once
var legacyStatus bool

func legacyErrorStatus() bool {
	legacyOnce.Do(func() {
		legacyStatus = os.Getenv("ZEBRA_LEGACY_ERROR_STATUS") == "1"
	})
	return legacyStatus
}

// ErrorWithHttpStatus 带HTTP状态码的错误响应
func ErrorWithHttpStatus(c *gin.Context, httpCode int, code int, message string) {
	c.JSON(httpCode, Response{
		Code:    code,
		Message: message,
	})
}

// TemplateHistoryResponse 模板修改历史响应结构
type TemplateHistoryResponse struct {
	ID         uint              `json:"id"`
	TemplateID uint              `json:"template_id"`
	Modifier   string            `json:"modifier"`
	Dockerfile string            `json:"dockerfile"`
	Pipeline   string            `json:"pipeline"`
	CreatedAt  timeutil.JSONTime `json:"created_at"`
}

type ClusterQueryConditions struct {
	Name        string `json:"name"`
	Enabled     *bool  `json:"enabled"`
	Vendor      string `json:"vendor"`
	Environment string `json:"environment"`
}

// RepoQueryConditions 仓库查询条件
type RepoQueryConditions struct {
	CName      string `json:"c_name"`
	EName      string `json:"e_name"`
	Department string `json:"department"`
	Language   string `json:"language"`
	Manager    string `json:"manager"`
	// GitServerID 非 nil 时按来源站点过滤。0 是有效值，表示「无来源」
	// （手工新增的历史数据 git_server_id=0），所以这里必须用指针区分「没传筛选」和「筛 0」。
	GitServerID *uint `json:"git_server_id"`
	// 项目级管控：RestrictRepos=true 时只返回 AllowedRepoIDs 里的项目。
	// 用单独布尔量而不是「ids 为空就不筛」——ids 为空恰恰表示「一个都不许看」。
	RestrictRepos   bool   `json:"-"`
	AllowedRepoIDs  []uint `json:"-"`
}

type ServerQueryConditions struct {
	Name     string `json:"name"`
	Host     string `json:"host"`
	IsActive *bool  `json:"is_active"`
}

type EnvQueryConditions struct {
	Name   string `json:"name"`
	Type   string `json:"type"`
	Status string `json:"status"`
}

type CloudProviderQueryConditions struct {
	Name     string `json:"name"`
	Provider string `json:"provider"`
	Status   string `json:"status"`
}

type DeploymentTemplateQueryConditions struct {
	Name         string `json:"name"`
	TemplateType string `json:"template_type"`
	Status       string `json:"status"`
	Creator      string `json:"creator"`
}

type LanguageQueryConditions struct {
	Name   string `json:"name"`
	Status string `json:"status"`
}

// ImageRepositoryQueryConditions 镜像仓库查询条件
type ImageRepositoryQueryConditions struct {
	Name string `json:"name"` // 仓库名称过滤
	URL  string `json:"url"`  // 仓库地址过滤
	Page int    `json:"page"` // 页码
	Size int    `json:"size"` // 每页数量
}
