package api

import (
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"

	"github.com/ZebraOps/zebra-cicd/internal/model"
	"github.com/ZebraOps/zebra-cicd/internal/platformconfig"
	"github.com/ZebraOps/zebra-cicd/internal/service"
	"github.com/ZebraOps/zebra-cicd/internal/types"
	"github.com/gin-gonic/gin"
)

// internal/api/deployApi.go 增强版
// CreateDeployTask 创建部署任务
// @Summary 创建部署任务
// @Description 创建一个新的部署任务，触发Jenkins构建并部署到K8s
// @Tags deploys
// @Accept json
// @Produce json
// @Param task body model.DeployTask true "部署任务信息"
// @Success 202 {object} map[string]uint
// @Failure 400 {object} map[string]string
// @Failure 500 {object} map[string]string
// @Router /api/deploys [post]
func createDeployTaskHandler(c *gin.Context, svc *service.DeployService) {
	var req model.DeployTask
	if err := c.ShouldBindJSON(&req); err != nil {
		types.Error(c, http.StatusBadRequest, err.Error())
		return
	}

	// 项目级管控：先确认这个应用所属项目在授权范围内，再看配置
	if !ensureAppInScope(c, svc, req.ProjectID) {
		return
	}

	// 只强制「应用 + 环境 + 集群」三件事：
	// Jenkins 任务名、镜像、模板都由「应用 × 环境」的部署配置解析，不该让调用方手填。
	if req.ProjectID == 0 || req.EnvID == 0 {
		types.Error(c, http.StatusBadRequest, "ProjectID（应用） 与 EnvID（环境）必填")
		return
	}
	// 先解析发布参数，调用方显式传了就以调用方为准（高级场景），没传就用配置里的值。
	pre, err := svc.ResolvePreflight(req.ProjectID, req.EnvID)
	if err != nil {
		types.Error(c, http.StatusBadRequest, err.Error())
		return
	}
	if !pre.Ready {
		types.Error(c, http.StatusBadRequest,
			"发布配置不完整，请先在「应用管理」补齐："+strings.Join(pre.Blockers, "；"))
		return
	}

	if req.K8sClusterID == 0 {
		req.K8sClusterID = pre.K8sClusterID
	}
	if req.K8sClusterID == 0 {
		types.Error(c, http.StatusBadRequest,
			"K8s 集群未指定：部署配置里没配，请求里也没给，请先选择集群")
		return
	}
	if req.K8sNamespace == "" {
		req.K8sNamespace = pre.K8sNamespace
	}
	if req.JenkinsJobName == "" {
		req.JenkinsJobName = pre.JenkinsJobName
	}
	if req.HarborProject == "" {
		req.HarborProject = pre.HarborProject
	}
	if req.ImageName == "" {
		req.ImageName = pre.ImageName
	}
	if req.DeploymentName == "" {
		req.DeploymentName = pre.DeploymentName
	}
	if req.GitRef == "" && service.NormalizeBuildSource(pre.BuildSource) == "release" {
		// 发布源是 release：按配置里的前缀自动取最新 tag，用户不用每次手选
		tag, err := svc.LatestTagByPrefix(pre.RepoID, pre.ReleasePrefix)
		if err != nil {
			types.Error(c, http.StatusBadRequest, err.Error())
			return
		}
		req.GitRef = tag
	}
	if req.GitRef == "" {
		req.GitRef = "main"
	}
	if req.K8sNamespace == "" {
		req.K8sNamespace = "default"
	}

	// 发起人由服务端按登录身份写入，客户端传什么都不认
	req.Operator = currentUserName(c)

	if err := svc.CreateTask(&req); err != nil {
		// 同应用同环境已有进行中任务 → 409，前端按"稍后再试"提示
		var inflight *service.TaskInFlightError
		if errors.As(err, &inflight) {
			types.Error(c, http.StatusConflict, err.Error())
			return
		}
		types.Error(c, http.StatusInternalServerError, err.Error())
		return
	}

	svc.RecordOperation(service.DeployOperation{
		Action: "deploy", TaskID: req.ID, Operator: currentUserName(c),
		Status: "accepted", Message: "发布任务已创建",
		Target: fmt.Sprintf("project=%d env=%d", req.ProjectID, req.EnvID),
	})
	types.Success(c, gin.H{"task_id": req.ID})
}

// GetDeployTask 获取部署任务
// @Summary 根据ID获取部署任务
// @Description 根据任务ID获取部署任务详情
// @Tags deploys
// @Produce json
// @Param id path int true "任务ID"
// @Success 200 {object} model.DeployTask
// @Failure 404 {object} map[string]string
// @Failure 500 {object} map[string]string
// @Router /api/deploys/{id} [get]
// createBatchHandler 批量发布：多个应用发到同一个环境，串行执行
func createBatchHandler(c *gin.Context, svc *service.DeployService) {
	var req service.BatchRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		types.Error(c, http.StatusBadRequest, err.Error())
		return
	}
	req.Operator = currentUserName(c)

	// 项目级管控：批量里只要有一个应用不在范围内，整批拒绝（避免半批成功）
	for _, appID := range req.ApplicationIDs {
		if !ensureAppInScope(c, svc, appID) {
			return
		}
	}

	// 批量上限走平台配置：串行执行时大批次会长时间占住队列，
	// 超限直接拒绝并提示拆批（比让用户等半小时再失败好）
	if maxBatch := platformconfig.Int(platformconfig.Key.MaxBatchSize, 20); maxBatch > 0 && len(req.ApplicationIDs) > maxBatch {
		types.Error(c, http.StatusBadRequest,
			fmt.Sprintf("一次最多批量发布 %d 个应用（本次 %d 个），请拆成多批", maxBatch, len(req.ApplicationIDs)))
		return
	}

	batchID, taskIDs, err := svc.CreateBatch(req)
	if err != nil {
		types.Error(c, http.StatusBadRequest, err.Error())
		return
	}
	svc.RecordOperation(service.DeployOperation{
		Action: "batch", BatchID: batchID, Operator: currentUserName(c),
		Status: "accepted", Message: fmt.Sprintf("批量发布 %d 个应用已入队", len(taskIDs)),
		Target: fmt.Sprintf("apps=%v", req.ApplicationIDs),
	})
	types.Success(c, gin.H{"batch_id": batchID, "task_ids": taskIDs, "count": len(taskIDs)})
}

// getBatchHandler 批次详情：按序号返回全部任务及其状态
func getBatchHandler(c *gin.Context, svc *service.DeployService) {
	// 项目级管控：整个批次都要在授权范围内
	if !ensureBatchInScope(c, svc, c.Param("batchID")) {
		return
	}
	tasks, err := svc.ListBatch(c.Param("batchID"))
	if err != nil {
		types.Error(c, http.StatusInternalServerError, err.Error())
		return
	}
	if len(tasks) == 0 {
		types.Error(c, http.StatusNotFound, "批次不存在")
		return
	}
	success, failed, running, waiting := 0, 0, 0, 0
	for _, t := range tasks {
		switch t.Status {
		case service.TaskStatusSuccess:
			success++
		case service.TaskStatusFailed, service.TaskStatusCancelled:
			failed++
		case service.TaskStatusPending:
			waiting++
		default:
			running++
		}
	}
	types.Success(c, gin.H{
		"batch_id": c.Param("batchID"),
		"tasks":    tasks,
		"summary": gin.H{
			"total": len(tasks), "success": success, "failed": failed,
			"running": running, "waiting": waiting,
		},
	})
}

// cancelBatchHandler 取消整个批次
func cancelBatchHandler(c *gin.Context, svc *service.DeployService) {
	// 项目级管控：整个批次都要在授权范围内
	if !ensureBatchInScope(c, svc, c.Param("batchID")) {
		return
	}
	n, err := svc.CancelBatch(c.Param("batchID"), currentUserName(c))
	if err != nil {
		svc.RecordOperation(service.DeployOperation{
			Action: "cancel", BatchID: c.Param("batchID"), Operator: currentUserName(c),
			Status: "failed", Message: err.Error(),
		})
		types.Error(c, http.StatusBadRequest, err.Error())
		return
	}
	svc.RecordOperation(service.DeployOperation{
		Action: "cancel", BatchID: c.Param("batchID"), Operator: currentUserName(c),
		Status: "accepted", Message: fmt.Sprintf("已取消批次中的 %d 个任务", n),
	})
	types.Success(c, gin.H{"cancelled": n})
}

// gitRefsHandler 选完「应用 + 环境」后，按部署配置的构建源拉分支或标签
func gitRefsHandler(c *gin.Context, svc *service.DeployService) {
	appID, _ := strconv.ParseUint(c.Query("application_id"), 10, 64)
	envID, _ := strconv.ParseUint(c.Query("env_id"), 10, 64)
	if appID == 0 || envID == 0 {
		types.Error(c, http.StatusBadRequest, "application_id 与 env_id 必填")
		return
	}
	kind, refs, err := svc.GitRefsForApplication(uint(appID), uint(envID), c.Query("kind"), c.Query("search"))
	if err != nil {
		// 拉不到不算致命：前端退回手填，别把整个表单卡死
		types.Error(c, http.StatusBadRequest, err.Error())
		return
	}
	types.Success(c, gin.H{"kind": kind, "refs": refs})
}

func getDeployTaskHandler(c *gin.Context, svc *service.DeployService) {
	idStr := c.Param("id")
	id, err := strconv.Atoi(idStr)
	if err != nil {
		types.Error(c, http.StatusBadRequest, "invalid id format")
		return
	}

	// 项目级管控：任务所属项目不在授权范围内直接 403
	if !ensureTaskInScope(c, svc, uint(id)) {
		return
	}
	t, err := svc.GetTask(uint(id))
	if err != nil {
		types.Error(c, http.StatusNotFound, "task not found")
		return
	}
	// 老任务没有参数快照（这个字段后加的），现算一份塞进响应，不写库：
	// 历史记录保持原样，详情页也能看到当时那套参数。
	if t.BuildParams == "" || t.DeployParams == "" {
		svc.SnapshotTaskParams(t)
	}
	// 必须走统一信封：前端 axios 拦截器只把 code=200 当成功，
	// 裸 JSON 会被判成错误，于是「详情抽屉自动刷新」永远拿不到新数据。
	types.Success(c, t)
}

// ListDeployTasks 分页查询部署任务
// @Summary 部署任务列表
// @Description 服务端分页列表，支持按状态/应用/环境筛选；前端不再依赖 sessionStorage 里的任务 id
// @Tags deploys
// @Produce json
// @Param status query string false "状态（PENDING/BUILDING/PUSHING/DEPLOYING/SUCCESS/FAILED）"
// @Param project_id query int false "应用ID"
// @Param env_id query int false "环境ID"
// @Param page query int false "页码" default(1)
// @Param size query int false "每页条数" default(10)
// @Success 200 {object} types.Response{data=types.PageResponse{records=[]model.DeployTask}}
// @Router /api/deploys [get]
func listDeployTasksHandler(c *gin.Context, svc *service.DeployService) {
	page, size := 1, 10
	if v, err := strconv.Atoi(c.Query("page")); err == nil && v > 0 {
		page = v
	}
	if v, err := strconv.Atoi(c.Query("size")); err == nil && v > 0 {
		size = v
	}
	if size > 100 {
		size = 100
	}

	projectID, _ := strconv.Atoi(c.Query("project_id"))
	envID, _ := strconv.Atoi(c.Query("env_id"))

	// 项目级管控：受限账号只看得到自己项目的发布记录
	restrict, repoIDs := repoScope(c)
	var allowedAppIDs []uint
	if restrict {
		ids, err := svc.AppIDsByRepos(repoIDs)
		if err != nil {
			types.Error(c, http.StatusInternalServerError, err.Error())
			return
		}
		allowedAppIDs = ids
	}
	tasks, total, err := svc.ListTasksScoped(c.Query("status"), uint(projectID), uint(envID), page, size, restrict, allowedAppIDs)
	if err != nil {
		types.Error(c, http.StatusInternalServerError, err.Error())
		return
	}
	if tasks == nil {
		tasks = []model.DeployTask{}
	}
	types.PageSuccess(c, total, tasks)
}

// GetDeployTaskEvents 任务状态时间线
// @Summary 部署任务状态时间线
// @Description 按发生顺序返回每次状态迁移（from/to/message/时间），用于详情页画时间线
// @Tags deploys
// @Produce json
// @Param id path int true "任务ID"
// @Success 200 {object} types.Response{data=[]model.DeployTaskEvent}
// @Router /api/deploys/{id}/events [get]
func getDeployTaskEventsHandler(c *gin.Context, svc *service.DeployService) {
	id, err := strconv.Atoi(c.Param("id"))
	if err != nil || id <= 0 {
		types.Error(c, http.StatusBadRequest, "invalid id format")
		return
	}

	// 项目级管控：任务所属项目不在授权范围内直接 403
	if !ensureTaskInScope(c, svc, uint(id)) {
		return
	}
	events, err := svc.GetTaskEvents(uint(id))
	if err != nil {
		types.Error(c, http.StatusInternalServerError, err.Error())
		return
	}
	if events == nil {
		events = []model.DeployTaskEvent{}
	}
	types.Success(c, events)
}

// RedeployTask 以历史任务为模板重新发布
// @Summary 重新发布
// @Description 复制一条历史任务的参数，新建一条任务并排队；原任务记录保持不变
// @Tags deploys
// @Produce json
// @Param id path int true "原任务ID"
// @Success 200 {object} types.Response{data=model.DeployTask}
// @Failure 404 {object} map[string]string
// @Router /api/deploys/{id}/redeploy [post]
func redeployTaskHandler(c *gin.Context, svc *service.DeployService) {
	id, err := strconv.Atoi(c.Param("id"))
	if err != nil || id <= 0 {
		types.Error(c, http.StatusBadRequest, "invalid id format")
		return
	}

	// 项目级管控：任务所属项目不在授权范围内直接 403
	if !ensureTaskInScope(c, svc, uint(id)) {
		return
	}
	task, err := svc.Redeploy(uint(id))
	if err != nil {
		svc.RecordOperation(service.DeployOperation{
			Action: "redeploy", TaskID: uint(id), Operator: currentUserName(c),
			Status: "failed", Message: err.Error(),
		})
		types.Error(c, http.StatusInternalServerError, err.Error())
		return
	}
	svc.RecordOperation(service.DeployOperation{
		Action: "redeploy", TaskID: uint(id), Operator: currentUserName(c),
		Status: "accepted", Message: "已按原参数重新发起",
	})
	types.Success(c, task)
}

// GetDeployTaskLogs 构建日志
// @Summary 查看构建日志
// @Description 优先从 Jenkins 取该次构建的 console 输出；取不到时退回任务上记录的本地日志文件
// @Tags deploys
// @Produce json
// @Param id path int true "任务ID"
// @Success 200 {object} types.Response{data=map[string]string}
// @Router /api/deploys/{id}/logs [get]
func getDeployTaskLogsHandler(c *gin.Context, svc *service.DeployService) {
	id, err := strconv.Atoi(c.Param("id"))
	if err != nil || id <= 0 {
		types.Error(c, http.StatusBadRequest, "invalid id format")
		return
	}

	// 项目级管控：任务所属项目不在授权范围内直接 403
	if !ensureTaskInScope(c, svc, uint(id)) {
		return
	}
	logText, source, err := svc.GetBuildLog(uint(id))
	if err != nil {
		// 找不到日志不是 500：任务可能还没触发构建，这是可解释的 404
		types.Error(c, http.StatusNotFound, err.Error())
		return
	}
	types.Success(c, gin.H{"log": logText, "source": source})
}

// GetDeployPreflight 解析「应用 + 环境」对应的发布参数
// @Summary 发布前参数解析
// @Description 根据应用与环境解析出 Jenkins 任务、模板、镜像等发布参数，并给出缺失项
// @Tags deploys
// @Produce json
// @Param application_id query int true "应用ID"
// @Param env_id query int true "环境ID"
// @Success 200 {object} types.Response{data=service.DeployPreflight}
// @Router /api/deploys/preflight [get]
func getDeployPreflightHandler(c *gin.Context, svc *service.DeployService) {
	appID, err1 := strconv.Atoi(c.Query("application_id"))
	envID, err2 := strconv.Atoi(c.Query("env_id"))
	if err1 != nil || err2 != nil || appID <= 0 || envID <= 0 {
		types.Error(c, http.StatusBadRequest, "application_id 与 env_id 必填且为正整数")
		return
	}

	// 项目级管控：别人的应用不给解析发布参数
	if !ensureAppInScope(c, svc, uint(appID)) {
		return
	}
	pre, err := svc.ResolvePreflight(uint(appID), uint(envID))
	if err != nil {
		types.Error(c, http.StatusNotFound, err.Error())
		return
	}
	types.Success(c, pre)
}

// GetPreviousSuccessHandler 查同一应用+环境下本任务之前的最近一个成功版本
// @Summary 上一个成功版本（回滚目标）
// @Tags deploys
// @Produce json
// @Param id path int true "任务ID"
// @Success 200 {object} types.Response{data=model.DeployTask}
// @Router /api/deploys/{id}/previous-success [get]
func getPreviousSuccessHandler(c *gin.Context, svc *service.DeployService) {
	id, err := strconv.Atoi(c.Param("id"))
	if err != nil {
		types.Error(c, http.StatusBadRequest, "invalid id format")
		return
	}
	// 项目级管控：回滚目标查询也算读别人的数据
	if !ensureTaskInScope(c, svc, uint(id)) {
		return
	}
	prev, err := svc.PreviousSuccessFor(uint(id))
	if err != nil {
		types.Error(c, http.StatusBadRequest, err.Error())
		return
	}
	types.Success(c, prev) // 没有则返回 null，前端据此隐藏回滚按钮
}

// RollbackDeployTaskHandler 一键回滚：用源任务（或它的上一个成功版本）的镜像重新部署
// @Summary 回滚到指定任务（或它的上一成功版本）
// @Tags deploys
// @Produce json
// @Param id path int true "任务ID"
// @Param target query string false "target=previous 时回滚到上一个成功版本"
// @Success 200 {object} types.Response{data=model.DeployTask}
// @Router /api/deploys/{id}/rollback [post]
func rollbackDeployTaskHandler(c *gin.Context, svc *service.DeployService) {
	id, err := strconv.Atoi(c.Param("id"))
	if err != nil {
		types.Error(c, http.StatusBadRequest, "invalid id format")
		return
	}

	// 项目级管控：回滚目标/来源任务任一不在授权范围内都不许动
	if !ensureTaskInScope(c, svc, uint(id)) {
		return
	}
	sourceID := uint(id)
	if c.Query("target") == "previous" {
		prev, e := svc.PreviousSuccessFor(uint(id))
		if e != nil {
			types.Error(c, http.StatusBadRequest, e.Error())
			return
		}
		if prev == nil {
			types.Error(c, http.StatusBadRequest, "找不到更早的成功版本，无法回滚")
			return
		}
		sourceID = prev.ID
	}

	task, err := svc.RollbackTask(sourceID, currentUserName(c))
	if err != nil {
		svc.RecordOperation(service.DeployOperation{
			Action: "rollback", TaskID: sourceID, Operator: currentUserName(c),
			Status: "failed", Message: err.Error(),
		})
		types.Error(c, http.StatusBadRequest, err.Error())
		return
	}
	// 记在**新任务**上：回查「这次回滚」应该按回滚产出的任务 id 查，
	// 而不是被回滚的那个旧任务（旧任务上只会有一条历史 deploy 记录）
	newID := uint(0)
	if task != nil {
		newID = task.ID
	}
	svc.RecordOperation(service.DeployOperation{
		Action: "rollback", TaskID: newID, Operator: currentUserName(c),
		Status: "accepted", Message: "回滚任务已入队",
		Target: "来源任务 " + fmt.Sprint(sourceID),
	})
	types.Success(c, task)
}

// PreviewDeployHandler 发布前预览：渲染模板 + 对 Deployment 做服务端 dry-run
// @Summary 发布前预览（dry-run）
// @Tags deploys
// @Accept json
// @Produce json
// @Param body body service.PreviewRequest true "预览参数"
// @Success 200 {object} types.Response{data=service.PreviewResult}
// @Router /api/deploys/preview [post]
func previewDeployHandler(c *gin.Context, svc *service.DeployService) {
	var req service.PreviewRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		types.Error(c, http.StatusBadRequest, err.Error())
		return
	}
	// 项目级管控：预览也会渲染别人的配置，必须挡
	if !ensureAppInScope(c, svc, req.ProjectID) {
		return
	}
	res, err := svc.PreviewDeployment(req)
	if err != nil {
		svc.RecordOperation(service.DeployOperation{
			Action: "preview", Operator: currentUserName(c),
			Status: "failed", Message: err.Error(),
			Target: fmt.Sprintf("project=%d env=%d", req.ProjectID, req.EnvID),
		})
		types.Error(c, http.StatusBadRequest, err.Error())
		return
	}
	svc.RecordOperation(service.DeployOperation{
		Action: "preview", Operator: currentUserName(c),
		Status: "accepted", Message: "预览（dry-run）完成",
		Target: fmt.Sprintf("project=%d env=%d", req.ProjectID, req.EnvID),
	})
	types.Success(c, res)
}

// CancelDeployTaskHandler 取消进行中的任务
// @Summary 取消发布任务
// @Tags deploys
// @Produce json
// @Param id path int true "任务ID"
// @Success 200 {object} types.Response
// @Router /api/deploys/{id}/cancel [post]
func cancelDeployTaskHandler(c *gin.Context, svc *service.DeployService) {
	id, err := strconv.Atoi(c.Param("id"))
	if err != nil {
		types.Error(c, http.StatusBadRequest, "invalid id format")
		return
	}
	// 项目级管控：任务所属项目不在授权范围内直接 403
	if !ensureTaskInScope(c, svc, uint(id)) {
		return
	}
	if err := svc.CancelTask(uint(id), currentUserName(c)); err != nil {
		svc.RecordOperation(service.DeployOperation{
			Action: "cancel", TaskID: uint(id), Operator: currentUserName(c),
			Status: "failed", Message: err.Error(),
		})
		types.Error(c, http.StatusBadRequest, err.Error())
		return
	}
	svc.RecordOperation(service.DeployOperation{
		Action: "cancel", TaskID: uint(id), Operator: currentUserName(c),
		Status: "accepted", Message: "任务已取消",
	})
	types.Success(c, gin.H{"task_id": id, "status": service.TaskStatusCancelled})
}

// ListVersionsHandler 同应用同环境的历史成功版本（回滚到任意版本用）
// @Summary 版本历史
// @Tags deploys
// @Produce json
// @Param id path int true "任务ID"
// @Success 200 {object} types.Response{data=[]service.VersionItem}
// @Router /api/deploys/{id}/versions [get]
func listVersionsHandler(c *gin.Context, svc *service.DeployService) {
	id, err := strconv.Atoi(c.Param("id"))
	if err != nil {
		types.Error(c, http.StatusBadRequest, "invalid id format")
		return
	}
	// 项目级管控：版本列表也属于任务所属项目的数据
	if !ensureTaskInScope(c, svc, uint(id)) {
		return
	}
	items, err := svc.ListVersions(uint(id), 20)
	if err != nil {
		types.Error(c, http.StatusBadRequest, err.Error())
		return
	}
	types.Success(c, items)
}

// RegisterDeployRoutes 注册部署相关路由
// retryBatchHandler 从失败处重试：只重跑没成功的，已上线的不动
func retryBatchHandler(c *gin.Context, svc *service.DeployService) {
	var req struct {
		FromSeq int `json:"from_seq"`
	}
	_ = c.ShouldBindJSON(&req)
	// 项目级管控：整个批次都要在授权范围内
	if !ensureBatchInScope(c, svc, c.Param("batchID")) {
		return
	}
	n, first, err := svc.RetryBatchFrom(c.Param("batchID"), req.FromSeq)
	if err != nil {
		types.Error(c, http.StatusBadRequest, err.Error())
		return
	}
	svc.RecordOperation(service.DeployOperation{
		Action: "retry", BatchID: c.Param("batchID"), TaskID: first,
		Operator: currentUserName(c), Status: "accepted",
		Message: fmt.Sprintf("从序号 %d 起重试了 %d 个任务", req.FromSeq, n),
	})
	types.Success(c, gin.H{"retried": n, "first_task_id": first})
}

// reorderBatchHandler 调整批次顺序（仅限未成功的任务）
func reorderBatchHandler(c *gin.Context, svc *service.DeployService) {
	var req struct {
		TaskIDs []uint `json:"task_ids"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		types.Error(c, http.StatusBadRequest, err.Error())
		return
	}
	// 项目级管控：批次里不许出现别人的任务
	if !ensureBatchInScope(c, svc, c.Param("batchID")) {
		return
	}
	if err := svc.ReorderBatch(c.Param("batchID"), req.TaskIDs); err != nil {
		types.Error(c, http.StatusBadRequest, err.Error())
		return
	}
	svc.RecordOperation(service.DeployOperation{
		Action: "reorder", BatchID: c.Param("batchID"), Operator: currentUserName(c),
		Status: "accepted", Message: fmt.Sprintf("重排 %d 个任务", len(req.TaskIDs)),
	})
	types.Success(c, gin.H{"message": "ok"})
}

func RegisterDeployRoutes(r *gin.Engine, svc *service.DeployService) {
	g := r.Group("/api/deploys")
	{
		// create deploy task
		g.POST("", func(c *gin.Context) {
			createDeployTaskHandler(c, svc)
		})

		// 批量发布（必须在 /:id 之前注册，否则 batch 会被当成任务 id）
		g.POST("/batch", func(c *gin.Context) {
			createBatchHandler(c, svc)
		})
		g.GET("/batch/:batchID", func(c *gin.Context) {
			getBatchHandler(c, svc)
		})
		g.POST("/batch/:batchID/cancel", func(c *gin.Context) {
			cancelBatchHandler(c, svc)
		})
		g.POST("/batch/:batchID/retry", func(c *gin.Context) {
			retryBatchHandler(c, svc)
		})
		g.POST("/batch/:batchID/reorder", func(c *gin.Context) {
			reorderBatchHandler(c, svc)
		})

		g.GET("/:id", func(c *gin.Context) {
			getDeployTaskHandler(c, svc)
		})

		// 发布中心列表：服务端分页 + 状态/应用/环境筛选
		g.GET("", func(c *gin.Context) {
			listDeployTasksHandler(c, svc)
		})

		// 任务详情页的时间线
		g.GET("/:id/events", func(c *gin.Context) {
			getDeployTaskEventsHandler(c, svc)
		})

		// 取消进行中的任务
		g.POST("/:id/cancel", func(c *gin.Context) {
			cancelDeployTaskHandler(c, svc)
		})
		// 历史版本（回滚到任意版本）
		g.GET("/:id/versions", func(c *gin.Context) {
			listVersionsHandler(c, svc)
		})

		// 查看上一个成功版本 / 一键回滚
		g.GET("/:id/previous-success", func(c *gin.Context) {
			getPreviousSuccessHandler(c, svc)
		})
		g.POST("/:id/rollback", func(c *gin.Context) {
			rollbackDeployTaskHandler(c, svc)
		})

		// 发布前预览（不给集群写任何东西）
		g.POST("/preview", func(c *gin.Context) {
			previewDeployHandler(c, svc)
		})

		// 发布前参数解析（应用 + 环境 → Jenkins/模板/镜像）
		g.GET("/preflight", func(c *gin.Context) {
			getDeployPreflightHandler(c, svc)
		})

		// 选完应用+环境后拉分支/标签（构建任务表单里的「Git 引用」）
		g.GET("/git-refs", func(c *gin.Context) {
			gitRefsHandler(c, svc)
		})

		// C18：以历史任务为模板重新发布
		g.POST("/:id/redeploy", func(c *gin.Context) {
			redeployTaskHandler(c, svc)
		})

		// C19：构建日志
		g.GET("/:id/logs", func(c *gin.Context) {
			getDeployTaskLogsHandler(c, svc)
		})
	}
}

// RegisterDeployStatsRoutes 发布统计（首页用）
func RegisterDeployStatsRoutes(r *gin.Engine, svc *service.DeployStatService) {
	g := r.Group("/api/stats")
	{
		g.GET("/deploys", func(c *gin.Context) {
			days, _ := strconv.Atoi(c.DefaultQuery("days", "7"))
			operator := c.Query("operator")
			// operator=me 时取当前登录人
			if operator == "me" {
				operator = currentUserName(c)
			}
			st, err := svc.Stats(days, operator)
			if err != nil {
				types.Error(c, http.StatusInternalServerError, err.Error())
				return
			}
			types.Success(c, st)
		})
		g.GET("/deploys/by-operator", func(c *gin.Context) {
			days, _ := strconv.Atoi(c.DefaultQuery("days", "7"))
			list, err := svc.ByOperator(days)
			if err != nil {
				types.Error(c, http.StatusInternalServerError, err.Error())
				return
			}
			types.Success(c, list)
		})
	}
}

// 部署操作流水：谁在什么时候对哪个任务/批次做过什么（部署类动作的「可回查状态」）。
//
// 之前重试/回滚/取消这类动作只返回「已提交」，验证规则无从回查，
// 只能断言「HTTP 200」——动作被静默丢弃也照样通过。这三个接口就是为了让回查成立。
func listDeployOperationsHandler(c *gin.Context, svc *service.DeployService) {
	limit, _ := strconv.Atoi(c.DefaultQuery("limit", "50"))
	list, err := svc.ListOperations(c.Query("action"), c.Query("operator"), limit)
	if err != nil {
		types.Error(c, http.StatusInternalServerError, err.Error())
		return
	}
	types.Success(c, list)
}

func listDeployOperationsByTaskHandler(c *gin.Context, svc *service.DeployService) {
	taskID, err := strconv.Atoi(c.Param("task_id"))
	if err != nil || taskID <= 0 {
		types.Error(c, http.StatusBadRequest, "invalid task_id")
		return
	}
	limit, _ := strconv.Atoi(c.DefaultQuery("limit", "50"))
	list, err := svc.ListOperationsByTask(uint(taskID), limit)
	if err != nil {
		types.Error(c, http.StatusInternalServerError, err.Error())
		return
	}
	types.Success(c, list)
}

func listDeployOperationsByBatchHandler(c *gin.Context, svc *service.DeployService) {
	batchID := c.Param("batch_id")
	if batchID == "" {
		types.Error(c, http.StatusBadRequest, "batch_id is required")
		return
	}
	limit, _ := strconv.Atoi(c.DefaultQuery("limit", "50"))
	list, err := svc.ListOperationsByBatch(batchID, limit)
	if err != nil {
		types.Error(c, http.StatusInternalServerError, err.Error())
		return
	}
	types.Success(c, list)
}

// RegisterDeployOperationRoutes 操作流水查询（只读）
func RegisterDeployOperationRoutes(r *gin.Engine, svc *service.DeployService) {
	g := r.Group("/api/deploy-operations")
	{
		g.GET("", func(c *gin.Context) { listDeployOperationsHandler(c, svc) })
		g.GET("/task/:task_id", func(c *gin.Context) { listDeployOperationsByTaskHandler(c, svc) })
		g.GET("/batch/:batch_id", func(c *gin.Context) { listDeployOperationsByBatchHandler(c, svc) })
	}
}

// TestNotifyHandler 「测试通知」按钮：按当前配置真发一条到飞书群。
// 失败原因原样返回，签名错/关键词不匹配/机器人被移除都要当场看见。
func TestNotifyHandler(c *gin.Context) {
	if err := service.TestNotify(); err != nil {
		types.Error(c, http.StatusBadRequest, err.Error())
		return
	}
	types.Success(c, gin.H{"sent": true})
}

// RegisterNotifyRoutes 通知相关动作
func RegisterNotifyRoutes(r *gin.Engine) {
	g := r.Group("/api/notify")
	{
		g.POST("/test", func(c *gin.Context) { TestNotifyHandler(c) })
	}
}

// GetReleaseDiffHandler 内容级差异：本次发布的渲染快照 vs 上一次成功发布的渲染快照。
//
// 与 /deploys/{id} 里的 changes 不同：changes 是 apply 之后从集群读回来的
// 「实际动了什么」，这里是 apply 之前「本来要部署什么」——模板少个变量、
// HPA 阈值被顺手改，只有后者看得出来。
func GetReleaseDiffHandler(c *gin.Context, svc *service.DeployService) {
	id, err := strconv.Atoi(c.Param("id"))
	if err != nil || id <= 0 {
		types.Error(c, http.StatusBadRequest, "invalid id format")
		return
	}
	if !ensureTaskInScope(c, svc, uint(id)) {
		return
	}
	changes, err := svc.ReleaseDiff(uint(id))
	if err != nil {
		types.Error(c, http.StatusBadRequest, err.Error())
		return
	}
	types.Success(c, gin.H{
		"task_id": id,
		"changes": changes,
		"count":   len(changes),
	})
}

// RegisterReleaseDiffRoutes 内容差异（只读）
func RegisterReleaseDiffRoutes(r *gin.Engine, svc *service.DeployService) {
	r.GET("/api/deploys/:id/diff", func(c *gin.Context) { GetReleaseDiffHandler(c, svc) })
}

// ===== 生产发布审批 =====

// ListApprovalsHandler 待审批列表（默认只看 pending）
func ListApprovalsHandler(c *gin.Context, svc *service.DeployService) {
	list, err := svc.ListApprovals(c.Query("status"))
	if err != nil {
		types.Error(c, http.StatusInternalServerError, err.Error())
		return
	}
	types.Success(c, gin.H{"approvals": list, "count": len(list)})
}

// GetApprovalHandler 单个任务的审批单（详情页展示「谁发起、还剩多久」）
func GetApprovalHandler(c *gin.Context, svc *service.DeployService) {
	id, err := strconv.Atoi(c.Param("id"))
	if err != nil || id <= 0 {
		types.Error(c, http.StatusBadRequest, "invalid id format")
		return
	}
	appr, err := svc.GetApproval(uint(id))
	if err != nil {
		types.Error(c, http.StatusInternalServerError, err.Error())
		return
	}
	types.Success(c, appr)
}

// decideApprovalHandler 批准/拒绝共用：自己批自己会被 service 拒绝（400）
func decideApprovalHandler(c *gin.Context, svc *service.DeployService, approve bool) {
	if !requireCap(c) {
		return
	}
	id, err := strconv.Atoi(c.Param("id"))
	if err != nil || id <= 0 {
		types.Error(c, http.StatusBadRequest, "invalid id format")
		return
	}
	var req struct {
		Reason string `json:"reason"`
	}
	_ = c.ShouldBindJSON(&req)

	actor := currentUserName(c)
	if err := svc.DecideApproval(uint(id), actor, approve, req.Reason); err != nil {
		act := "reject"
		if approve {
			act = "approve"
		}
		audit(c, "deploy.approval."+act, "task", fmt.Sprint(id), err.Error(), "failed", 0, uint(id), "")
		types.Error(c, http.StatusBadRequest, err.Error())
		return
	}
	act := "reject"
	if approve {
		act = "approve"
	}
	audit(c, "deploy.approval."+act, "task", fmt.Sprint(id), "审批完成", "success", 0, uint(id), "")
	types.Success(c, gin.H{"task_id": id, "approved": approve})
}

// RegisterApprovalRoutes 生产审批（写操作用 requireCap 拦）
func RegisterApprovalRoutes(r *gin.Engine, svc *service.DeployService) {
	g := r.Group("/api")
	{
		g.GET("/approvals", func(c *gin.Context) { ListApprovalsHandler(c, svc) })
		g.GET("/deploys/:id/approval", func(c *gin.Context) { GetApprovalHandler(c, svc) })
		g.POST("/deploys/:id/approve", func(c *gin.Context) { decideApprovalHandler(c, svc, true) })
		g.POST("/deploys/:id/reject", func(c *gin.Context) { decideApprovalHandler(c, svc, false) })
	}
}
