package api

import (
	"errors"
	"net/http"
	"strings"

	"github.com/ZebraOps/zebra-cicd/internal/types"
	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

// classifyWriteError 把「写操作失败」分成客户端错误与服务端故障。
//
// 为什么必须分：CICD 的 5xx 挂了告警（网关 5xx 比例、SLO 错误预算燃烧）。
// 如果「同名重复」「引用的对象不存在」这类调用方问题也返回 500，告警就会
// 被这类请求长期刷响，值班看到 5xx 时无法判断到底是不是平台坏了——
// 这比没有告警更糟。
func classifyWriteError(err error) (int, string) {
	if err == nil {
		return http.StatusOK, ""
	}
	msg := err.Error()
	lower := strings.ToLower(msg)

	switch {
	case errors.Is(err, gorm.ErrRecordNotFound), strings.Contains(lower, "record not found"):
		return http.StatusNotFound, msg
	case strings.Contains(lower, "duplicate key"), strings.Contains(lower, "unique constraint"),
		strings.Contains(msg, "Error 1062"):
		// 唯一冲突：调用方给的名字已存在，是 409 不是 500
		return http.StatusConflict, msg
	case strings.Contains(lower, "violates foreign key"), strings.Contains(lower, "foreign key constraint"):
		return http.StatusBadRequest, msg
	case strings.Contains(lower, "no such container"), strings.Contains(lower, "no such object"),
		strings.Contains(lower, "no such file"):
		return http.StatusNotFound, msg
	case strings.Contains(msg, "不支持的动作"), strings.Contains(msg, "不能为空"),
		strings.Contains(lower, "invalid"), strings.Contains(msg, "参数错误"):
		return http.StatusBadRequest, msg
	}
	return http.StatusInternalServerError, msg
}

// writeErr 统一写错误响应：能判成客户端错误的给 4xx，否则 500。
func writeErr(c *gin.Context, err error) {
	code, msg := classifyWriteError(err)
	types.Error(c, code, msg)
}
