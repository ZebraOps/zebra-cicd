package middleware

import (
	"strconv"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promauto"
)

// CICD 的 RED 指标。
//
// route 用 c.FullPath()（路由模板）而不是真实路径：像 /api/deploys/123 这种带 ID
// 的路径当标签会让时间序列数量随任务数无限增长，几周就把存储和查询拖垮。
var (
	httpRequests = promauto.NewCounterVec(prometheus.CounterOpts{
		Name: "zebra_cicd_http_requests_total",
		Help: "CICD 处理的请求数（按方法/路由模板/状态码）",
	}, []string{"method", "route", "status"})

	httpDuration = promauto.NewHistogramVec(prometheus.HistogramOpts{
		Name:    "zebra_cicd_http_request_duration_seconds",
		Help:    "CICD 请求耗时",
		Buckets: []float64{0.005, 0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1, 2.5, 5, 10},
	}, []string{"method", "route"})
)

// Metrics 记录请求计数与耗时。
func Metrics() gin.HandlerFunc {
	return func(c *gin.Context) {
		start := time.Now()
		c.Next()

		route := c.FullPath()
		if route == "" {
			route = "__unmatched__"
		}
		httpRequests.WithLabelValues(c.Request.Method, route, strconv.Itoa(c.Writer.Status())).Inc()
		httpDuration.WithLabelValues(c.Request.Method, route).Observe(time.Since(start).Seconds())
	}
}
