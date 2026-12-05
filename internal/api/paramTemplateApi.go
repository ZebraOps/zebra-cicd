package api

import (
	"net/http"
	"strconv"

	"github.com/ZebraOps/zebra-cicd/internal/service"
	"github.com/ZebraOps/zebra-cicd/internal/types"
	"github.com/gin-gonic/gin"
)

// RegisterParamTemplateRoutes 参数模板（构建参数 / 部署参数）
//
// 参数模板是一组可复用的键值，模板本体只写 {{KEY}}：
//   - 部署模板：REPLICAS / CPU_REQUEST / CPU_LIMIT / MEM_REQUEST / MEM_LIMIT / HPA_* 等
//   - 构建模板：BUILD_PATH / DOCKERFILE / BUILD_ARGS 等
func RegisterParamTemplateRoutes(r *gin.Engine, svc *service.ParamTemplateService) {
	g := r.Group("/api/param-templates")
	{
		g.GET("", func(c *gin.Context) {
			list, err := svc.List(c.Query("kind"))
			if err != nil {
				types.Error(c, http.StatusInternalServerError, err.Error())
				return
			}
			types.Success(c, gin.H{"records": list, "total": len(list)})
		})

		g.GET("/:id", func(c *gin.Context) {
			id, err := strconv.Atoi(c.Param("id"))
			if err != nil {
				types.Error(c, http.StatusBadRequest, "invalid id")
				return
			}
			row, err := svc.Get(uint(id))
			if err != nil {
				types.Error(c, http.StatusNotFound, err.Error())
				return
			}
			types.Success(c, row)
		})

		g.POST("", func(c *gin.Context) {
			var req service.ParamTemplateRequest
			if err := c.ShouldBindJSON(&req); err != nil {
				types.Error(c, http.StatusBadRequest, "参数格式错误: "+err.Error())
				return
			}
			req.Operator = c.GetHeader("X-User-Name")
			row, err := svc.Create(req)
			if err != nil {
				types.Error(c, http.StatusBadRequest, err.Error())
				return
			}
			types.Success(c, row)
		})

		// 历史版本（每次修改前自动快照；参数模板一改，所有引用它的项目下次发布就变）
		g.GET("/:id/history", func(c *gin.Context) {
			id, err := strconv.Atoi(c.Param("id"))
			if err != nil {
				types.Error(c, http.StatusBadRequest, "invalid id")
				return
			}
			rows, err := svc.ListHistory(uint(id))
			if err != nil {
				types.Error(c, http.StatusInternalServerError, err.Error())
				return
			}
			types.Success(c, rows)
		})

		g.POST("/:id/history/:historyId/restore", func(c *gin.Context) {
			id, err := strconv.Atoi(c.Param("id"))
			hid, err2 := strconv.Atoi(c.Param("historyId"))
			if err != nil || err2 != nil {
				types.Error(c, http.StatusBadRequest, "invalid id")
				return
			}
			row, err := svc.RestoreHistory(uint(id), uint(hid), c.GetHeader("X-User-Name"))
			if err != nil {
				types.Error(c, http.StatusBadRequest, err.Error())
				return
			}
			types.Success(c, row)
		})

		g.PUT("/:id", func(c *gin.Context) {
			id, err := strconv.Atoi(c.Param("id"))
			if err != nil {
				types.Error(c, http.StatusBadRequest, "invalid id")
				return
			}
			var req service.ParamTemplateRequest
			if err := c.ShouldBindJSON(&req); err != nil {
				types.Error(c, http.StatusBadRequest, "参数格式错误: "+err.Error())
				return
			}
			req.Operator = c.GetHeader("X-User-Name")
			row, err := svc.Update(uint(id), req)
			if err != nil {
				types.Error(c, http.StatusBadRequest, err.Error())
				return
			}
			types.Success(c, row)
		})

		g.DELETE("/:id", func(c *gin.Context) {
			id, err := strconv.Atoi(c.Param("id"))
			if err != nil {
				types.Error(c, http.StatusBadRequest, "invalid id")
				return
			}
			if err := svc.Delete(uint(id)); err != nil {
				types.Error(c, http.StatusBadRequest, err.Error())
				return
			}
			types.Success(c, gin.H{"message": "deleted"})
		})
	}
}
