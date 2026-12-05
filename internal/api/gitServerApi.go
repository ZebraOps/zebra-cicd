package api

import (
	"net/http"
	"strconv"

	"github.com/ZebraOps/zebra-cicd/internal/model"
	"github.com/ZebraOps/zebra-cicd/internal/service"
	"github.com/ZebraOps/zebra-cicd/internal/types"
	"github.com/gin-gonic/gin"
)

// listGitServersHandler 代码仓库服务列表（token 打码，只返回是否已配置）
func listGitServersHandler(c *gin.Context, svc *service.GitServerService) {
	items, err := svc.List(c.Query("keyword"))
	if err != nil {
		types.Error(c, http.StatusInternalServerError, err.Error())
		return
	}
	types.Success(c, gin.H{"records": items, "total": len(items)})
}

func createGitServerHandler(c *gin.Context, svc *service.GitServerService) {
	var req model.GitServer
	if err := c.ShouldBindJSON(&req); err != nil {
		types.Error(c, http.StatusBadRequest, err.Error())
		return
	}
	if err := svc.Create(&req); err != nil {
		types.Error(c, http.StatusBadRequest, err.Error())
		return
	}
	types.Success(c, req.ToView())
}

func updateGitServerHandler(c *gin.Context, svc *service.GitServerService) {
	id, err := strconv.ParseUint(c.Param("id"), 10, 64)
	if err != nil {
		types.Error(c, http.StatusBadRequest, "无效的 ID")
		return
	}
	var req model.GitServer
	if err := c.ShouldBindJSON(&req); err != nil {
		types.Error(c, http.StatusBadRequest, err.Error())
		return
	}
	updated, err := svc.Update(uint(id), &req)
	if err != nil {
		types.Error(c, http.StatusBadRequest, err.Error())
		return
	}
	types.Success(c, updated.ToView())
}

func deleteGitServerHandler(c *gin.Context, svc *service.GitServerService) {
	id, err := strconv.ParseUint(c.Param("id"), 10, 64)
	if err != nil {
		types.Error(c, http.StatusBadRequest, "无效的 ID")
		return
	}
	if err := svc.Delete(uint(id)); err != nil {
		types.Error(c, http.StatusInternalServerError, err.Error())
		return
	}
	types.Success(c, gin.H{"message": "deleted"})
}

// testGitServerHandler 用已保存的配置测连通性（结果会写回该行）
func testGitServerHandler(c *gin.Context, svc *service.GitServerService) {
	id, err := strconv.ParseUint(c.Param("id"), 10, 64)
	if err != nil {
		types.Error(c, http.StatusBadRequest, "无效的 ID")
		return
	}
	res, err := svc.TestByID(uint(id))
	if err != nil {
		types.Error(c, http.StatusBadRequest, err.Error())
		return
	}
	types.Success(c, res)
}

// testGitServerDraftHandler 表单还没保存时先测一把（令牌留空且带 id 时用库里的）
func testGitServerDraftHandler(c *gin.Context, svc *service.GitServerService) {
	var req struct {
		model.GitServer
		ID uint `json:"id"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		types.Error(c, http.StatusBadRequest, err.Error())
		return
	}
	res, err := svc.TestDraft(&req.GitServer, req.ID)
	if err != nil {
		types.Error(c, http.StatusBadRequest, err.Error())
		return
	}
	types.Success(c, res)
}

// syncReposHandler 从该站点同步项目到「项目管理 → 项目列表」
func syncReposHandler(c *gin.Context, svc *service.GitServerService) {
	id, err := strconv.ParseUint(c.Param("id"), 10, 64)
	if err != nil {
		types.Error(c, http.StatusBadRequest, "无效的 ID")
		return
	}
	res, err := svc.SyncRepos(uint(id))
	if err != nil {
		types.Error(c, http.StatusBadRequest, err.Error())
		return
	}
	types.Success(c, res)
}

// listGitProjectsHandler 浏览站点里的项目（导入用：分页 + 关键字搜索）
func listGitProjectsHandler(c *gin.Context, svc *service.GitServerService) {
	id, err := strconv.ParseUint(c.Param("id"), 10, 64)
	if err != nil {
		types.Error(c, http.StatusBadRequest, "无效的 ID")
		return
	}
	page, _ := strconv.Atoi(c.DefaultQuery("page", "1"))
	size, _ := strconv.Atoi(c.DefaultQuery("size", "10"))
	items, total, err := svc.ListProjects(uint(id), c.Query("search"), page, size)
	if err != nil {
		types.Error(c, http.StatusBadRequest, err.Error())
		return
	}
	types.Success(c, gin.H{"records": items, "total": total, "page": page, "size": size})
}

// listGitRefsHandler 列项目的分支或标签（构建任务选 Git 引用用）
func listGitRefsHandler(c *gin.Context, svc *service.GitServerService) {
	id, err := strconv.ParseUint(c.Param("id"), 10, 64)
	if err != nil {
		types.Error(c, http.StatusBadRequest, "无效的 ID")
		return
	}
	// 用项目完整路径而不是数字 ID：GitHub/Gitee 的分支接口只认 owner/repo
	projectPath := c.Query("path")
	if projectPath == "" {
		types.Error(c, http.StatusBadRequest, "缺少 path（项目完整路径，如 zebra-ops/zebra-cicd）")
		return
	}
	kind := c.DefaultQuery("kind", "branch")
	refs, err := svc.ListRefs(uint(id), projectPath, kind, c.Query("search"))
	if err != nil {
		types.Error(c, http.StatusBadRequest, err.Error())
		return
	}
	types.Success(c, gin.H{"kind": kind, "refs": refs})
}

// importGitProjectsHandler 把选中的站点项目导入项目列表
func importGitProjectsHandler(c *gin.Context, svc *service.GitServerService) {
	id, err := strconv.ParseUint(c.Param("id"), 10, 64)
	if err != nil {
		types.Error(c, http.StatusBadRequest, "无效的 ID")
		return
	}
	var req struct {
		// 传项目完整路径（owner/repo）：三平台通用
		ProjectPaths []string `json:"project_paths"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		types.Error(c, http.StatusBadRequest, err.Error())
		return
	}
	res, err := svc.ImportProjects(uint(id), req.ProjectPaths)
	if err != nil {
		types.Error(c, http.StatusBadRequest, err.Error())
		return
	}
	types.Success(c, res)
}

// getGitProjectHandler 取单个项目详情（新建仓库时选完项目自动带出字段）
func getGitProjectHandler(c *gin.Context, svc *service.GitServerService) {
	id, err := strconv.ParseUint(c.Param("id"), 10, 64)
	if err != nil {
		types.Error(c, http.StatusBadRequest, "无效的 ID")
		return
	}
	path := c.Query("path")
	if path == "" {
		types.Error(c, http.StatusBadRequest, "缺少 path")
		return
	}
	d, err := svc.GetProjectDetail(uint(id), path)
	if err != nil {
		types.Error(c, http.StatusBadRequest, err.Error())
		return
	}
	types.Success(c, d)
}

// RegisterGitServerRoutes 注册代码仓库服务相关路由
func RegisterGitServerRoutes(r *gin.Engine, svc *service.GitServerService) {
	g := r.Group("/api/git-servers")
	{
		g.GET("", func(c *gin.Context) { listGitServersHandler(c, svc) })
		g.POST("", func(c *gin.Context) { createGitServerHandler(c, svc) })
		g.PUT("/:id", func(c *gin.Context) { updateGitServerHandler(c, svc) })
		g.DELETE("/:id", func(c *gin.Context) { deleteGitServerHandler(c, svc) })
		g.POST("/test", func(c *gin.Context) { testGitServerDraftHandler(c, svc) })
		g.POST("/:id/test", func(c *gin.Context) { testGitServerHandler(c, svc) })
		g.POST("/:id/sync-repos", func(c *gin.Context) { syncReposHandler(c, svc) })
		// 浏览站点里的项目 / 分支 / 标签（导入与选 Git 引用用）
		g.GET("/:id/projects", func(c *gin.Context) { listGitProjectsHandler(c, svc) })
		g.GET("/:id/project", func(c *gin.Context) { getGitProjectHandler(c, svc) })
		g.GET("/:id/refs", func(c *gin.Context) { listGitRefsHandler(c, svc) })
		g.POST("/:id/import-repos", func(c *gin.Context) { importGitProjectsHandler(c, svc) })
	}
}
