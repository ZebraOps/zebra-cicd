package api

import "github.com/gin-gonic/gin"

// currentUserName 取当前请求的登录用户名。
//
// 网关验完 JWT 后会把 X-User-Id / X-User-Name 注入上游请求头（见 ZebraGateway
// internal/middleware/auth.go），CICD 自己不再解 token。
// 取不到时返回 "system"：宁可留个能看懂的占位，也不要写空字符串——
// 空值在列表里看起来像「字段没做」。
func currentUserName(c *gin.Context) string {
	if n := c.GetHeader("X-User-Name"); n != "" {
		return n
	}
	return "system"
}
