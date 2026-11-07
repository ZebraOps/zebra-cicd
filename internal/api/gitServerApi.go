package api

import (
	"net/http"
	"strconv"

	"github.com/ZebraOps/ZebraCICD/internal/model"
	"github.com/ZebraOps/ZebraCICD/internal/service"
	"github.com/ZebraOps/ZebraCICD/internal/types"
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
	}
}
