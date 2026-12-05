package api

import (
	"strings"

	"github.com/ZebraOps/zebra-cicd/internal/types"
	"github.com/gin-gonic/gin"
)

// RouteItem 一个接口的功能点定义，直接喂给 RBAC 的 /functions/sync
type RouteItem struct {
	FuncName   string `json:"func_name"`
	URI        string `json:"uri"`
	MethodType string `json:"method_type"`
	GroupName  string `json:"group_name"`
}

// 发布中心相关的路径前缀（其余算基础设施）
var publishPrefixes = []string{
	"/cicd/api/deploys", "/cicd/api/applications", "/cicd/api/application/",
	"/cicd/api/repos", "/cicd/api/repo", "/cicd/api/templates",
	"/cicd/api/build-templates", "/cicd/api/deployment-templates",
	"/cicd/api/envs", "/cicd/api/batch",
}

var skipPrefixes = []string{"/docs", "/swagger", "/health"}

// RoutesHandler 返回本服务已注册的全部路由
//
// 为什么放在服务里而不是前端维护清单：staticFunctions.ts 是手写的，
// 接口一改就会失真（漏掉的新接口对普通用户默认拒绝，功能会「凭空坏掉」）。
// gin 的 Routes() 是运行时真相，前端点一次「同步功能」即可对齐。
func RoutesHandler(r *gin.Engine) gin.HandlerFunc {
	return func(c *gin.Context) {
		seen := map[string]struct{}{}
		out := make([]RouteItem, 0, 200)
		for _, rt := range r.Routes() {
			if rt.Method == "HEAD" || rt.Method == "OPTIONS" {
				continue
			}
			path := rt.Path
			skip := false
			for _, p := range skipPrefixes {
				if strings.HasPrefix(path, p) {
					skip = true
					break
				}
			}
			if skip {
				continue
			}
			// 服务本地路径 → 网关路径；:param → {param}
			uri := toGatewayPath(path)
			key := rt.Method + " " + uri
			if _, ok := seen[key]; ok {
				continue
			}
			seen[key] = struct{}{}
			out = append(out, RouteItem{
				FuncName:   key,
				URI:        uri,
				MethodType: rt.Method,
				GroupName:  groupOf(uri),
			})
		}
		types.Success(c, out)
	}
}

func toGatewayPath(p string) string {
	seg := strings.Split(p, "/")
	for i, s := range seg {
		if strings.HasPrefix(s, ":") {
			seg[i] = "{" + strings.TrimPrefix(s, ":") + "}"
		}
	}
	p = strings.Join(seg, "/")
	if strings.HasPrefix(p, "/api/") {
		return "/cicd" + p
	}
	return p
}

func groupOf(uri string) string {
	for _, p := range publishPrefixes {
		if strings.HasPrefix(uri, p) {
			return "发布中心"
		}
	}
	return "基础设施"
}
