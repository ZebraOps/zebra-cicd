package api

import (
	"net/http"
	"strings"

	"github.com/ZebraOps/zebra-cicd/internal/service"
	"github.com/ZebraOps/zebra-cicd/internal/types"
	"github.com/gin-gonic/gin"
)

var authzSvc *service.AuthzService

// SetAuthzService 注入授权服务（main 里调用）；未注入时不做拦截
func SetAuthzService(s *service.AuthzService) { authzSvc = s }

// requestToken 从 Authorization 头或 ?token= 取令牌。
// WebSocket 和 window.open（下载）带不了请求头，只能走 query。
func requestToken(c *gin.Context) string {
	if h := c.GetHeader("Authorization"); strings.HasPrefix(h, "Bearer ") {
		return strings.TrimPrefix(h, "Bearer ")
	}
	return c.Query("token")
}

// requireCap 高危动作的事前拦截：无权限直接 403 并返回需要授予的 URI。
// 返回 true 表示放行。
func requireCap(c *gin.Context) bool {
	if authzSvc == nil {
		return true
	}
	path := c.FullPath()
	if path == "" {
		path = c.Request.URL.Path
	}
	allowed, err := authzSvc.Check(requestToken(c), c.Request.Method, path)
	if err != nil {
		// 高危动作 fail-closed：RBAC 挂了就拒绝，避免「权限服务不可用 = 人人可执行」
		types.Error(c, http.StatusForbidden, "无法校验权限: "+err.Error())
		return false
	}
	if !allowed {
		audit(c, "permission.denied", "path", path, c.Request.Method+" "+path, "failed", 0, 0, "")
		types.Error(c, http.StatusForbidden,
			"权限不足：需要授权 "+c.Request.Method+" "+path+"（在 RBAC 里把该 URI 加到功能权限并授予角色）")
		return false
	}
	return true
}

// capabilityProbes 前端「按钮是否显示」用的能力清单。
// 每一项给一个样例请求路径，复用 Check 的匹配逻辑判断用户是否被授权。
var capabilityProbes = map[string]struct {
	Method string
	Path   string
}{
	"pod.terminal":       {"GET", "/api/k8s/clusters/1/pods/pod-x/terminal"},
	"pod.transfer":       {"POST", "/api/k8s/clusters/1/pods/pod-x/upload"},
	"workload.restart":   {"POST", "/api/k8s/clusters/1/workloads/Deployment/app/restart"},
	"pod.diagnostics":    {"GET", "/api/k8s/clusters/1/diagnose-context"},
	"pod.delete":         {"DELETE", "/api/k8s/clusters/1/pods/default/pod-x"},
	"node.terminal":      {"GET", "/api/linux-machines/1/terminal"},
	"container.terminal": {"GET", "/api/linux-machines/1/containers/c-x/terminal"},
	"container.action":   {"POST", "/api/linux-machines/1/containers/c-x/restart"},
	"node.transfer":      {"POST", "/api/linux-machines/1/upload"},
	"batch.command":      {"POST", "/api/linux-machines/batch-command"},
	"configmap.update":   {"PUT", "/api/k8s/clusters/1/configmaps/cm-x"},
	"secret.update":      {"PUT", "/api/k8s/clusters/1/secrets/sec-x"},
}

// CapabilitiesHandler 返回当前用户在各高危动作上的权限，前端据此决定按钮显不显示
func CapabilitiesHandler(c *gin.Context) {
	out := map[string]bool{}
	if authzSvc == nil {
		for k := range capabilityProbes {
			out[k] = true
		}
		types.Success(c, out)
		return
	}
	token := requestToken(c)
	for key, probe := range capabilityProbes {
		ok, err := authzSvc.Check(token, probe.Method, probe.Path)
		if err != nil {
			out[key] = false
			continue
		}
		out[key] = ok
	}
	types.Success(c, out)
}
