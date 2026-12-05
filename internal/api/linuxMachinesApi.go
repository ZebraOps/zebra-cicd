package api

import (
	"net/http"
	"strconv"
	"time"

	"github.com/ZebraOps/zebra-cicd/internal/model"
	"github.com/ZebraOps/zebra-cicd/internal/service" // 添加此行
	"github.com/ZebraOps/zebra-cicd/internal/types"
	"github.com/gin-gonic/gin"
)

// GetServerHandler 根据ID获取服务器
// @Summary 根据ID获取服务器
// @Description 根据服务器ID获取服务器详情
// @Tags linux-machines
// @Produce json
// @Param id path int true "服务器ID"
// @Success 200 {object} model.Server
// @Failure 400 {object} map[string]string
// @Failure 404 {object} map[string]string
// @Failure 500 {object} map[string]string
// @Router /api/linux-machines/{id} [get]
// maskServerCredential 抹掉私钥/密码再返回。
// 原来 GET /api/linux-machines 会把 root 的私钥明文吐出来，
// 任何有「节点管理」权限的人都能拿走——和 Git 站点那边「令牌只写不读」保持一致。
func maskServerCredential(s *model.Server) *model.Server {
	if s == nil {
		return nil
	}
	s.HasCredential = s.PrivateKey != "" || s.Password != ""
	s.PrivateKey = ""
	s.Password = ""
	return s
}
func GetServerHandler(c *gin.Context, svc *service.ServerService) {
	idStr := c.Param("id")
	id, err := strconv.Atoi(idStr)
	if err != nil {
		types.Error(c, http.StatusBadRequest, "invalid id format")
		return
	}

	server, err := svc.GetServerByID(uint(id))
	if err != nil {
		types.Error(c, http.StatusNotFound, "server not found")
		return
	}
	types.Success(c, maskServerCredential(server))
}

// ListServersHandler 获取服务器列表
// @Summary 获取服务器列表
// @Description 获取所有服务器的列表，支持按名称、主机等条件查询
// @Tags linux-machines
// @Produce json
// @Param name query string false "服务器名称"
// @Param host query string false "服务器主机地址"
// @Param isActive query bool false "是否激活"
// @Param page query int false "页码" default(1)
// @Param size query int false "页数" default(10)
// @Success 200 {object} types.Response{data=types.PageResponse{records=[]model.Server}}
// @Failure 500 {object} map[string]string
// @Router /api/linux-machines [get]
func ListServersHandler(c *gin.Context, svc *service.ServerService) {
	// 解析查询参数
	name := c.Query("name")
	host := c.Query("host")
	isActiveStr := c.Query("isActive")

	var isActive *bool
	if isActiveStr != "" {
		isActiveVal, err := strconv.ParseBool(isActiveStr)
		if err == nil {
			isActive = &isActiveVal
		}
	}

	// 解析分页参数
	page := 1
	size := 10

	if pageStr := c.Query("page"); pageStr != "" {
		if p, err := strconv.Atoi(pageStr); err == nil && p > 0 {
			page = p
		}
	}

	if sizeStr := c.Query("size"); sizeStr != "" {
		if s, err := strconv.Atoi(sizeStr); err == nil && s > 0 {
			size = s
		}
	}

	// 构建查询条件
	conditions := types.ServerQueryConditions{
		Name:     name,
		Host:     host,
		IsActive: isActive,
	}

	// 调用服务层获取分页数据
	servers, total, err := svc.ListServersWithConditions(conditions, page, size)
	if err != nil {
		types.Error(c, http.StatusInternalServerError, err.Error())
		return
	}

	for i := range servers {
		maskServerCredential(&servers[i])
	}
	types.PageSuccess(c, total, servers)
}

// CreateServerHandler 创建服务器
// @Summary 创建服务器
// @Description 创建一个新的服务器连接信息
// @Tags linux-machines
// @Accept json
// @Produce json
// @Param server body model.Server true "服务器信息"
// @Success 201 {object} model.Server
// @Failure 400 {object} map[string]string
// @Failure 500 {object} map[string]string
// @Router /api/linux-machines [post]
func CreateServerHandler(c *gin.Context, svc *service.ServerService) {
	var req model.Server
	if err := c.ShouldBindJSON(&req); err != nil {
		types.Error(c, http.StatusBadRequest, err.Error())
		return
	}
	if err := svc.CreateServer(&req); err != nil {
		types.Error(c, http.StatusInternalServerError, err.Error())
		return
	}
	types.Success(c, maskServerCredential(&req))
}

// UpdateServerHandler 更新服务器
// @Summary 更新服务器
// @Description 根据服务器ID更新服务器信息
// @Tags linux-machines
// @Accept json
// @Produce json
// @Param id path int true "服务器ID"
// @Param server body model.Server true "服务器信息"
// @Success 200 {object} model.Server
// @Failure 400 {object} map[string]string
// @Failure 404 {object} map[string]string
// @Failure 500 {object} map[string]string
// @Router /api/linux-machines/{id} [put]
func UpdateServerHandler(c *gin.Context, svc *service.ServerService) {
	idStr := c.Param("id")
	id, err := strconv.Atoi(idStr)
	if err != nil {
		types.Error(c, http.StatusBadRequest, "invalid id format")
		return
	}

	// 检查服务器是否存在
	existingServer, err := svc.GetServerByID(uint(id))
	if err != nil {
		types.Error(c, http.StatusNotFound, "server not found")
		return
	}

	var req model.Server
	if err := c.ShouldBindJSON(&req); err != nil {
		types.Error(c, http.StatusBadRequest, err.Error())
		return
	}

	// 选择性更新字段
	if req.Name != "" {
		existingServer.Name = req.Name
	}
	if req.Description != "" {
		existingServer.Description = req.Description
	}
	if req.Host != "" {
		existingServer.Host = req.Host
	}
	if req.Port != 0 {
		existingServer.Port = req.Port
	}
	if req.Username != "" {
		existingServer.Username = req.Username
	}
	if req.AuthType != "" {
		existingServer.AuthType = req.AuthType
	}
	if req.Password != "" {
		existingServer.Password = req.Password
	}
	if req.PrivateKey != "" {
		existingServer.PrivateKey = req.PrivateKey
	}
	existingServer.IsActive = req.IsActive

	if err := svc.UpdateServer(existingServer); err != nil {
		types.Error(c, http.StatusInternalServerError, err.Error())
		return
	}
	types.Success(c, maskServerCredential(existingServer))
}

// DeleteServerHandler 删除服务器
// @Summary 删除服务器
// @Description 根据服务器ID删除服务器
// @Tags linux-machines
// @Produce json
// @Param id path int true "服务器ID"
// @Success 200 {object} map[string]string
// @Failure 400 {object} map[string]string
// @Failure 404 {object} map[string]string
// @Failure 500 {object} map[string]string
// @Router /api/linux-machines/{id} [delete]
func DeleteServerHandler(c *gin.Context, svc *service.ServerService) {
	idStr := c.Param("id")
	id, err := strconv.Atoi(idStr)
	if err != nil {
		types.Error(c, http.StatusBadRequest, "invalid id format")
		return
	}

	if err := svc.DeleteServer(uint(id)); err != nil {
		types.Error(c, http.StatusInternalServerError, err.Error())
		return
	}
	types.Success(c, gin.H{"message": "server deleted successfully"})
}

// ConnectServerHandler 连接服务器
// @Summary 连接服务器
// @Description 测试连接到服务器
// @Tags linux-machines
// @Produce json
// @Param id path int true "服务器ID"
// @Success 200 {object} map[string]string
// @Failure 400 {object} map[string]string
// @Failure 500 {object} map[string]string
// @Router /api/linux-machines/{id}/connect [post]
func ConnectServerHandler(c *gin.Context, svc *service.ServerService) {
	idStr := c.Param("id")
	id, err := strconv.Atoi(idStr)
	if err != nil {
		types.Error(c, http.StatusBadRequest, "invalid id format")
		return
	}

	if err := svc.TestConnection(uint(id)); err != nil {
		types.Error(c, http.StatusInternalServerError, err.Error())
		return
	}
	types.Success(c, gin.H{"message": "connection successful"})
}

// ListContainersHandler 获取Docker容器列表
// @Summary 获取Docker容器列表
// @Description 获取服务器上的Docker容器列表
// @Tags linux-machines
// @Produce json
// @Param id path int true "服务器ID"
// @Success 200 {array} model.DockerContainer
// @Failure 400 {object} map[string]string
// @Failure 500 {object} map[string]string
// @Router /api/linux-machines/{id}/containers [get]
func ListContainersHandler(c *gin.Context, svc *service.ServerService) {
	idStr := c.Param("id")
	id, err := strconv.Atoi(idStr)
	if err != nil {
		types.Error(c, http.StatusBadRequest, "invalid id format")
		return
	}

	containers, err := svc.ListContainers(uint(id))
	if err != nil {
		types.Error(c, http.StatusInternalServerError, err.Error())
		return
	}
	types.Success(c, containers)
}

// RegisterServerRoutes 注册服务器相关路由
func RegisterServerRoutes(r *gin.Engine, svc *service.ServerService) {
	g := r.Group("/api/linux-machines")
	{
		// 创建服务器
		g.POST("", func(c *gin.Context) {
			CreateServerHandler(c, svc)
		})

		// 获取服务器列表
		g.GET("", func(c *gin.Context) {
			ListServersHandler(c, svc)
		})

		// 根据ID获取服务器
		g.GET("/:id", func(c *gin.Context) {
			GetServerHandler(c, svc)
		})

		// 更新服务器
		g.PUT("/:id", func(c *gin.Context) {
			UpdateServerHandler(c, svc)
		})

		// 删除服务器
		g.DELETE("/:id", func(c *gin.Context) {
			DeleteServerHandler(c, svc)
		})

		// 测试连接服务器
		g.POST("/:id/connect", func(c *gin.Context) {
			ConnectServerHandler(c, svc)
		})

		// 获取容器列表
		// 节点终端（SSH shell）
		g.GET("/:id/terminal", func(c *gin.Context) { NodeTerminalHandler(c, svc) })

		// 容器终端（docker exec -it）
		g.GET("/:id/containers/:cid/terminal", func(c *gin.Context) { ContainerTerminalHandler(c, svc) })

		// 节点文件下载/上传（container 非空时作用于容器内）
		g.GET("/:id/download", func(c *gin.Context) { NodeDownloadHandler(c, svc) })
		g.POST("/:id/upload", func(c *gin.Context) { NodeUploadHandler(c, svc) })
		// 容器日志
		// 主机指标（SSH 采集）
		g.GET("/:id/metrics", func(c *gin.Context) { HostMetricsHandler(c, svc) })

		// 容器启停重启
		g.POST("/:id/containers/:cid/:action", func(c *gin.Context) { ContainerActionHandler(c, svc) })

		// 批量命令
		g.POST("/batch-command", func(c *gin.Context) { BatchCommandHandler(c, svc) })

		g.GET("/:id/containers/:cid/logs", func(c *gin.Context) { ContainerLogsHandler(c, svc) })
		g.GET("/:id/containers", func(c *gin.Context) {
			ListContainersHandler(c, svc)
		})
	}
}

// HostMetricsHandler 主机指标
func HostMetricsHandler(c *gin.Context, svc *service.ServerService) {
	id, err := strconv.Atoi(c.Param("id"))
	if err != nil {
		types.Error(c, http.StatusBadRequest, "invalid id format")
		return
	}
	m, err := svc.HostMetrics(uint(id))
	if err != nil {
		types.Error(c, http.StatusInternalServerError, err.Error())
		return
	}
	types.Success(c, m)
}

// ContainerActionHandler 容器 start/stop/restart
func ContainerActionHandler(c *gin.Context, svc *service.ServerService) {
	if !requireCap(c) {
		return
	}
	id, err := strconv.Atoi(c.Param("id"))
	if err != nil {
		types.Error(c, http.StatusBadRequest, "invalid id format")
		return
	}
	out, err := svc.ContainerAction(uint(id), c.Param("cid"), c.Param("action"))
	result := "success"
	detail := c.Param("action") + " " + c.Param("cid")
	if err != nil {
		result = "failed"
		detail += " | " + err.Error()
	}
	audit(c, service.ActionContainerAction, "container", c.Param("cid"), detail, result, 0, uint(id), "")
	if err != nil {
		types.Error(c, http.StatusInternalServerError, err.Error())
		return
	}
	types.Success(c, map[string]string{"output": out})
}

// BatchCommandHandler 一批机器执行同一条命令
func BatchCommandHandler(c *gin.Context, svc *service.ServerService) {
	if !requireCap(c) {
		return
	}
	var req struct {
		ServerIDs []uint `json:"server_ids" binding:"required"`
		Command   string `json:"command" binding:"required"`
		TimeoutS  int    `json:"timeout_s"`
		// DryRun=true：只返回目标清单与一次性确认码，不连机器、不执行
		DryRun bool `json:"dry_run"`
		// ConfirmToken：第 1 步拿到的确认码，5 分钟内有效且绑定「同一批机器 + 同一条命令」
		ConfirmToken string `json:"confirm_token"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		types.Error(c, http.StatusBadRequest, "参数错误: "+err.Error())
		return
	}
	timeout := time.Duration(req.TimeoutS) * time.Second
	ids := ""
	for i, sid := range req.ServerIDs {
		if i > 0 {
			ids += ","
		}
		ids += strconv.Itoa(int(sid))
	}

	if req.DryRun {
		preview, token := svc.BatchPreview(req.ServerIDs, req.Command, timeout)
		audit(c, service.ActionBatchCommand, "node", ids,
			"批量命令预览（"+strconv.Itoa(len(req.ServerIDs))+" 台）: "+req.Command, "success", 0, 0, "")
		types.Success(c, gin.H{"preview": preview, "confirm_token": token, "expires_in": 300,
			"note": "确认后带 confirm_token 再提交一次才会真正执行"})
		return
	}

	// 没有确认码就不执行：批量命令打错机器组是一次性的、不可回滚的伤害
	if err := service.ConsumeBatchConfirm(req.ConfirmToken, req.ServerIDs, req.Command); err != nil {
		types.Error(c, http.StatusBadRequest, err.Error())
		return
	}
	audit(c, service.ActionBatchCommand, "node", ids,
		"批量执行（"+strconv.Itoa(len(req.ServerIDs))+" 台）: "+req.Command, "success", 0, 0, "")
	types.Success(c, svc.BatchCommand(req.ServerIDs, req.Command, timeout))
}
