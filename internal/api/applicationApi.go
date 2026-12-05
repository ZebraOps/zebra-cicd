package api

import (
	"net/http"
	"strconv"

	"github.com/ZebraOps/zebra-cicd/internal/model"
	"github.com/ZebraOps/zebra-cicd/internal/service"
	"github.com/ZebraOps/zebra-cicd/internal/types"
	"github.com/gin-gonic/gin"
)

// CreateApplicationHandler 创建应用服务
// @Summary 创建应用服务
// @Description 基于仓库创建应用服务
// @Tags applications
// @Accept json
// @Produce json
// @Param application body model.ApplicationRequest true "应用服务信息"
// @Success 201 {object} model.ApplicationResponse
// @Failure 400 {object} map[string]string
// @Failure 500 {object} map[string]string
// @Router /api/applications [post]
func CreateApplicationHandler(c *gin.Context, svc *service.ApplicationService) {
	var req model.ApplicationRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		types.Error(c, http.StatusBadRequest, err.Error())
		return
	}

	// 项目级管控：只能在授权项目下建应用
	if restrict, repoIDs := repoScope(c); restrict && !containsUint(repoIDs, req.RepoID) {
		denyOutOfScope(c)
		return
	}
	application, err := svc.CreateApplication(&req)
	if err != nil {
		types.Error(c, http.StatusInternalServerError, err.Error())
		return
	}

	types.Success(c, application)
}

// ListApplicationsHandler 获取应用服务列表
// @Summary 获取应用服务列表
// @Description 根据仓库ID获取应用服务列表
// @Tags applications
// @Produce json
// @Param id query int true "仓库ID"
// @Success 200 {array} model.ApplicationResponse
// @Failure 400 {object} map[string]string
// @Failure 500 {object} map[string]string
// @Router /api/applications [get]
func ListApplicationsHandler(c *gin.Context, svc *service.ApplicationService) {
	// 兼容两种写法：?repo_id=（与报错文案一致）和 ?id=（历史行为）
	repoIDStr := c.Query("repo_id")
	if repoIDStr == "" {
		repoIDStr = c.Query("id")
	}
	if repoIDStr == "" {
		// 不带 repo_id 就返回全部：发布任务页的「应用」筛选需要跨仓库的全部应用，
		// 而它并没有仓库上下文。原来这里直接 400，导致下拉框永远是空的。
		applications, err := svc.ListAllApplications()
		if err != nil {
			types.Error(c, http.StatusInternalServerError, err.Error())
			return
		}
		applications = filterAppsInScope(c, applications)
		if applications == nil {
			applications = []model.ApplicationResponse{}
		}
		types.Success(c, applications)
		return
	}

	repoID, err := strconv.Atoi(repoIDStr)
	if err != nil {
		types.Error(c, http.StatusBadRequest, "invalid repo_id format")
		return
	}

	// 项目级管控：查别人的仓库应用等于越权，直接挡
	if restrict, repoIDs := repoScope(c); restrict && !containsUint(repoIDs, uint(repoID)) {
		denyOutOfScope(c)
		return
	}
	applications, err := svc.ListApplicationsByRepoID(uint(repoID))
	if err != nil {
		types.Error(c, http.StatusInternalServerError, err.Error())
		return
	}

	types.Success(c, applications)
}

// GetApplicationByIDHandler 根据ID获取应用服务
// @Summary 根据ID获取应用服务
// @Description 根据应用服务ID获取详细信息
// @Tags applications
// @Produce json
// @Param id path int true "应用服务ID"
// @Success 200 {object} model.Application
// @Failure 400 {object} map[string]string
// @Failure 404 {object} map[string]string
// @Failure 500 {object} map[string]string
// @Router /api/applications/{id} [get]
func GetApplicationByIDHandler(c *gin.Context, svc *service.ApplicationService) {
	idStr := c.Param("id")
	id, err := strconv.Atoi(idStr)
	if err != nil {
		types.Error(c, http.StatusBadRequest, "invalid id format")
		return
	}

	// 项目级管控：应用所属项目不在授权范围内直接 403
	if !ensureApplicationInScope(c, svc, uint(id)) {
		return
	}
	application, err := svc.GetApplicationByID(uint(id))
	if err != nil {
		types.Error(c, http.StatusNotFound, "application not found")
		return
	}

	types.Success(c, application)
}

// UpdateApplicationHandler 更新应用服务
// @Summary 更新应用服务
// @Description 根据ID更新应用服务信息
// @Tags applications
// @Accept json
// @Produce json
// @Param id path int true "应用服务ID"
// @Param application body model.ApplicationRequest true "应用服务信息"
// @Success 200 {object} model.Application
// @Failure 400 {object} map[string]string
// @Failure 404 {object} map[string]string
// @Failure 500 {object} map[string]string
// @Router /api/applications/{id} [put]
func UpdateApplicationHandler(c *gin.Context, svc *service.ApplicationService) {
	idStr := c.Param("id")
	id, err := strconv.Atoi(idStr)
	if err != nil {
		types.Error(c, http.StatusBadRequest, "invalid id format")
		return
	}

	// 项目级管控：应用所属项目不在授权范围内直接 403
	if !ensureApplicationInScope(c, svc, uint(id)) {
		return
	}

	var req model.ApplicationRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		types.Error(c, http.StatusBadRequest, err.Error())
		return
	}

	application, err := svc.UpdateApplication(uint(id), &req)
	if err != nil {
		types.Error(c, http.StatusInternalServerError, err.Error())
		return
	}

	types.Success(c, application)
}

// DeleteApplicationHandler 删除应用服务
// @Summary 删除应用服务
// @Description 根据ID删除应用服务及其相关部署配置
// @Tags applications
// @Produce json
// @Param id path int true "应用服务ID"
// @Success 200 {object} map[string]string
// @Failure 400 {object} map[string]string
// @Failure 404 {object} map[string]string
// @Failure 500 {object} map[string]string
// @Router /api/applications/{id} [delete]
func DeleteApplicationHandler(c *gin.Context, svc *service.ApplicationService) {
	idStr := c.Param("id")
	id, err := strconv.Atoi(idStr)
	if err != nil {
		types.Error(c, http.StatusBadRequest, "invalid id format")
		return
	}

	// 项目级管控：应用所属项目不在授权范围内直接 403
	if !ensureApplicationInScope(c, svc, uint(id)) {
		return
	}
	if err := svc.DeleteApplication(uint(id)); err != nil {
		types.Error(c, http.StatusInternalServerError, err.Error())
		return
	}

	types.Success(c, gin.H{"message": "application deleted successfully"})
}

// CreateApplicationDeploymentHandler 创建应用部署配置
// @Summary 创建应用部署配置
// @Description 为应用服务创建部署配置
// @Tags application-deployments
// @Accept json
// @Produce json
// @Param deployment body model.ApplicationDeploymentRequest true "部署配置信息"
// @Success 201 {object} model.ApplicationDeploymentResponse
// @Failure 400 {object} map[string]string
// @Failure 500 {object} map[string]string
// @Router /api/application/template [post]
func CreateApplicationDeploymentHandler(c *gin.Context, svc *service.ApplicationService) {
	var req model.ApplicationDeploymentRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		types.Error(c, http.StatusBadRequest, err.Error())
		return
	}

	deployment, err := svc.CreateApplicationDeployment(&req, currentUserName(c))
	if err != nil {
		types.Error(c, http.StatusInternalServerError, err.Error())
		return
	}

	types.Success(c, deployment)
}

// ListApplicationDeploymentsHandler 获取应用部署配置列表
// @Summary 获取应用部署配置列表
// @Description 根据应用服务ID获取部署配置列表
// @Tags application-deployments
// @Produce json
// @Param application_id query int true "应用服务ID"
// @Success 200 {array} model.ApplicationDeployment
// @Failure 400 {object} map[string]string
// @Failure 500 {object} map[string]string
// @Router /api/application/template [get]
func ListApplicationDeploymentsHandler(c *gin.Context, svc *service.ApplicationService) {
	appIDStr := c.Query("application_id")
	if appIDStr == "" {
		types.Error(c, http.StatusBadRequest, "application_id is required")
		return
	}

	appID, err := strconv.Atoi(appIDStr)
	if err != nil {
		types.Error(c, http.StatusBadRequest, "invalid application_id format")
		return
	}

	// 项目级管控：按应用查询也要看归属
	if !ensureApplicationInScope(c, svc, uint(appID)) {
		return
	}
	deployments, err := svc.ListDeploymentsByApplicationID(uint(appID))
	if err != nil {
		types.Error(c, http.StatusInternalServerError, err.Error())
		return
	}

	types.Success(c, deployments)
}

// GetApplicationDeploymentByIDHandler 根据ID获取应用部署配置
// @Summary 根据ID获取应用部署配置
// @Description 根据部署配置ID获取详细信息
// @Tags application-deployments
// @Produce json
// @Param id path int true "部署配置ID"
// @Success 200 {object} model.ApplicationDeploymentResponse
// @Failure 400 {object} map[string]string
// @Failure 404 {object} map[string]string
// @Failure 500 {object} map[string]string
// @Router /api/application/template/{id} [get]
func GetApplicationDeploymentByIDHandler(c *gin.Context, svc *service.ApplicationService) {
	idStr := c.Param("id")
	id, err := strconv.Atoi(idStr)
	if err != nil {
		types.Error(c, http.StatusBadRequest, "invalid id format")
		return
	}

	// 项目级管控：应用所属项目不在授权范围内直接 403
	if !ensureApplicationInScope(c, svc, uint(id)) {
		return
	}
	deployment, err := svc.GetApplicationDeploymentByID(uint(id))
	if err != nil {
		types.Error(c, http.StatusNotFound, "deployment not found")
		return
	}

	types.Success(c, deployment)
}

// UpdateApplicationDeploymentHandler 更新应用部署配置
// @Summary 更新应用部署配置
// @Description 根据ID更新部署配置信息
// @Tags application-deployments
// @Accept json
// @Produce json
// @Param id path int true "部署配置ID"
// @Param deployment body model.ApplicationDeploymentRequest true "部署配置信息"
// @Success 200 {object} model.ApplicationDeploymentResponse
// @Failure 400 {object} map[string]string
// @Failure 404 {object} map[string]string
// @Failure 500 {object} map[string]string
// @Router /api/application/template/{id} [put]
func UpdateApplicationDeploymentHandler(c *gin.Context, svc *service.ApplicationService) {
	idStr := c.Param("id")
	id, err := strconv.Atoi(idStr)
	if err != nil {
		types.Error(c, http.StatusBadRequest, "invalid id format")
		return
	}

	var req model.ApplicationDeploymentRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		types.Error(c, http.StatusBadRequest, err.Error())
		return
	}

	deployment, err := svc.UpdateApplicationDeployment(uint(id), &req, currentUserName(c))
	if err != nil {
		types.Error(c, http.StatusInternalServerError, err.Error())
		return
	}

	types.Success(c, deployment)
}

// ListDeploymentHistoryHandler 部署配置的变更历史（谁在什么时候把模板/集群改成了什么）
func ListDeploymentHistoryHandler(c *gin.Context, svc *service.ApplicationService) {
	id, err := strconv.ParseUint(c.Param("id"), 10, 64)
	if err != nil {
		types.Error(c, 400, "无效的配置ID")
		return
	}
	items, err := svc.ListDeploymentHistory(uint(id), 50)
	if err != nil {
		types.Error(c, 500, err.Error())
		return
	}
	types.Success(c, items)
}

// CopyApplicationDeploymentHandler 把一条部署配置复制到其它环境
// @Summary 复制部署配置到其它环境
// @Tags application-deployments
// @Accept json
// @Produce json
// @Param id path int true "源部署配置ID"
// @Param body body object true "目标环境ID列表"
// @Success 200 {object} map[string]interface{}
// @Router /api/application/template/{id}/copy [post]
func CopyApplicationDeploymentHandler(c *gin.Context, svc *service.ApplicationService) {
	id, err := strconv.Atoi(c.Param("id"))
	if err != nil {
		types.Error(c, http.StatusBadRequest, "invalid id format")
		return
	}

	// 项目级管控：源部署配置所属应用要在授权范围内
	if dep, e := svc.GetApplicationDeploymentByID(uint(id)); e == nil {
		if !ensureApplicationInScope(c, svc, dep.ApplicationID) {
			return
		}
	}

	var req struct {
		TargetEnvironmentIDs []uint `json:"target_environment_ids"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		types.Error(c, http.StatusBadRequest, err.Error())
		return
	}

	created, skipped, err := svc.CopyApplicationDeployment(uint(id), req.TargetEnvironmentIDs, currentUserName(c))
	if err != nil {
		types.Error(c, http.StatusBadRequest, err.Error())
		return
	}
	types.Success(c, map[string]interface{}{"created": created, "skipped": skipped})
}

// DeleteApplicationDeploymentHandler 删除应用部署配置
// @Summary 删除应用部署配置
// @Description 根据ID删除部署配置
// @Tags application-deployments
// @Produce json
// @Param id path int true "部署配置ID"
// @Success 200 {object} map[string]string
// @Failure 400 {object} map[string]string
// @Failure 404 {object} map[string]string
// @Failure 500 {object} map[string]string
// @Router /api/application/template/{id} [delete]
func DeleteApplicationDeploymentHandler(c *gin.Context, svc *service.ApplicationService) {
	idStr := c.Param("id")
	id, err := strconv.Atoi(idStr)
	if err != nil {
		types.Error(c, http.StatusBadRequest, "invalid id format")
		return
	}

	if err := svc.DeleteApplicationDeployment(uint(id), currentUserName(c)); err != nil {
		types.Error(c, http.StatusInternalServerError, err.Error())
		return
	}

	types.Success(c, gin.H{"message": "deployment deleted successfully"})
}

// ListDeploymentsByEnvironmentHandler 根据环境获取部署配置列表
// @Summary 根据环境获取部署配置列表
// @Description 根据环境ID获取该环境下所有的部署配置
// @Tags application-deployments
// @Produce json
// @Param environment_id query int true "环境ID"
// @Success 200 {array} model.ApplicationDeployment
// @Failure 400 {object} map[string]string
// @Failure 500 {object} map[string]string
// @Router /api/application/template/environment [get]
func ListDeploymentsByEnvironmentHandler(c *gin.Context, svc *service.ApplicationService) {
	envIDStr := c.Query("environment_id")
	if envIDStr == "" {
		types.Error(c, http.StatusBadRequest, "environment_id is required")
		return
	}

	envID, err := strconv.Atoi(envIDStr)
	if err != nil {
		types.Error(c, http.StatusBadRequest, "invalid environment_id format")
		return
	}

	deployments, err := svc.ListDeploymentsByEnvironmentID(uint(envID))
	if err != nil {
		types.Error(c, http.StatusInternalServerError, err.Error())
		return
	}

	if restrict, repoIDs := repoScope(c); restrict {
		out := make([]model.ApplicationDeployment, 0, len(deployments))
		for _, d := range deployments {
			if app, e := svc.GetApplicationByID(d.ApplicationID); e == nil && containsUint(repoIDs, app.RepoID) {
				out = append(out, d)
			}
		}
		deployments = out
	}

	types.Success(c, deployments)
}

// RegisterApplicationRoutes 注册应用服务相关路由
func RegisterApplicationRoutes(r *gin.Engine, svc *service.ApplicationService) {
	appGroup := r.Group("/api/applications")
	{
		// 应用服务相关路由
		appGroup.POST("", func(c *gin.Context) {
			CreateApplicationHandler(c, svc)
		})
		appGroup.GET("", func(c *gin.Context) {
			ListApplicationsHandler(c, svc)
		})
		appGroup.GET("/:id", func(c *gin.Context) {
			GetApplicationByIDHandler(c, svc)
		})
		appGroup.PUT("/:id", func(c *gin.Context) {
			UpdateApplicationHandler(c, svc)
		})
		appGroup.DELETE("/:id", func(c *gin.Context) {
			DeleteApplicationHandler(c, svc)
		})
	}

	deployGroup := r.Group("/api/application/template")
	{
		// 应用部署配置相关路由
		deployGroup.POST("", func(c *gin.Context) {
			CreateApplicationDeploymentHandler(c, svc)
		})
		deployGroup.GET("", func(c *gin.Context) {
			ListApplicationDeploymentsHandler(c, svc)
		})
		deployGroup.GET("/environment", func(c *gin.Context) {
			ListDeploymentsByEnvironmentHandler(c, svc)
		})
		deployGroup.GET("/:id", func(c *gin.Context) {
			GetApplicationDeploymentByIDHandler(c, svc)
		})
		deployGroup.PUT("/:id", func(c *gin.Context) {
			UpdateApplicationDeploymentHandler(c, svc)
		})
		deployGroup.POST("/:id/copy", func(c *gin.Context) {
			CopyApplicationDeploymentHandler(c, svc)
		})
		deployGroup.DELETE("/:id", func(c *gin.Context) {
			DeleteApplicationDeploymentHandler(c, svc)
		})
		deployGroup.GET("/:id/history", func(c *gin.Context) {
			ListDeploymentHistoryHandler(c, svc)
		})
	}
}

// filterAppsInScope 按 X-Allowed-Repos 裁剪应用列表；不限时原样返回。
func filterAppsInScope(c *gin.Context, apps []model.ApplicationResponse) []model.ApplicationResponse {
	restrict, repoIDs := repoScope(c)
	if !restrict {
		return apps
	}
	out := make([]model.ApplicationResponse, 0, len(apps))
	for _, a := range apps {
		if containsUint(repoIDs, a.RepoID) {
			out = append(out, a)
		}
	}
	return out
}

func containsUint(list []uint, v uint) bool {
	for _, x := range list {
		if x == v {
			return true
		}
	}
	return false
}

// ensureApplicationInScope 应用级校验：先查应用所属仓库，再看是否在授权范围内。
// 返回 false 表示已经写过响应。
func ensureApplicationInScope(c *gin.Context, svc *service.ApplicationService, appID uint) bool {
	restrict, repoIDs := repoScope(c)
	if !restrict {
		return true
	}
	app, err := svc.GetApplicationByID(appID)
	if err != nil {
		types.Error(c, http.StatusNotFound, "应用不存在")
		return false
	}
	if !containsUint(repoIDs, app.RepoID) {
		denyOutOfScope(c)
		return false
	}
	return true
}