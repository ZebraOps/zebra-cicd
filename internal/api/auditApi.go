package api

import (
	"net/http"
	"strconv"
	"time"

	"github.com/ZebraOps/zebra-cicd/internal/service"
	"github.com/ZebraOps/zebra-cicd/internal/types"
	"github.com/gin-gonic/gin"
)

// auditSvc 由 main 注入；没注入时审计调用自动跳过（不 panic，不影响业务）
var auditSvc *service.AuditService

// SetAuditService 注入审计服务
func SetAuditService(s *service.AuditService) { auditSvc = s }

// audit 记一条审计。动作在 api 层落，因为这里才有 gin.Context（能拿到操作人）。
func audit(c *gin.Context, action, targetKind, target, detail, result string, clusterID, serverID uint, namespace string) {
	if auditSvc == nil {
		return
	}
	auditSvc.Record(service.AuditEntry{
		User: currentUserName(c), Action: action, TargetKind: targetKind, Target: target,
		ClusterID: clusterID, ServerID: serverID, Namespace: namespace,
		Detail: detail, Result: result, ClientIP: c.ClientIP(),
	})
}

// RegisterAuditRoutes 审计查询
func RegisterAuditRoutes(r *gin.Engine, svc *service.AuditService) {
	g := r.Group("/api/audit-logs")
	{
		g.GET("", func(c *gin.Context) {
			page, _ := strconv.Atoi(c.DefaultQuery("page", "1"))
			size, _ := strconv.Atoi(c.DefaultQuery("size", "20"))
			clusterID, _ := strconv.Atoi(c.Query("cluster_id"))
			serverID, _ := strconv.Atoi(c.Query("server_id"))
			var since *time.Time
			if d := c.Query("since"); d != "" {
				if t, err := time.Parse(time.RFC3339, d); err == nil {
					since = &t
				}
			}
			list, total, err := svc.List(service.AuditFilter{
				User: c.Query("user"), Action: c.Query("action"),
				Result: c.Query("result"), ActionPrefix: c.Query("action_prefix"),
				ClusterID: uint(clusterID), ServerID: uint(serverID),
				Since: since, Page: page, Size: size,
			})
			if err != nil {
				types.Error(c, http.StatusInternalServerError, err.Error())
				return
			}
			types.PageSuccess(c, total, list)
		})

		g.GET("/actions", func(c *gin.Context) {
			types.Success(c, svc.Actions())
		})

		// 注：能力清单挂在 /api/authz 下，见 RegisterAuthzRoutes
	}
}
