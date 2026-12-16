package service

import (
	"strconv"

	"github.com/ZebraOps/zebra-cicd/internal/model"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promauto"
)

// 业务指标：发布本身的结果与耗时。
//
// 为什么不能只看 HTTP RED：发布是异步任务，接口 200 不代表发成功；
// 「发布失败率」这种告警只能从任务终态算，不能从网关的 5xx 推。
var (
	deployTasksTotal = promauto.NewCounterVec(prometheus.CounterOpts{
		Name: "zebra_cicd_deploy_tasks_total",
		Help: "发布任务终态计数（按状态与环境）",
	}, []string{"status", "env_id"})

	deployTaskDuration = promauto.NewHistogramVec(prometheus.HistogramOpts{
		Name:    "zebra_cicd_deploy_task_duration_seconds",
		Help:    "发布任务从开始到终态的耗时",
		Buckets: []float64{5, 15, 30, 60, 120, 300, 600, 1200, 2400, 4800},
	}, []string{"status"})
)

// recordTaskMetrics 任务到终态后记一笔。失败只打日志——指标不能反过来影响发布。
func (s *DeployService) recordTaskMetrics(taskID uint, status string) {
	var t model.DeployTask
	if err := s.db.Select("id", "env_id", "status", "started_at", "finished_at").First(&t, taskID).Error; err != nil {
		return
	}
	deployTasksTotal.WithLabelValues(status, strconv.Itoa(int(t.EnvID))).Inc()
	if !t.StartedAt.IsZero() && !t.FinishedAt.IsZero() && t.FinishedAt.After(t.StartedAt) {
		deployTaskDuration.WithLabelValues(status).Observe(t.FinishedAt.Sub(t.StartedAt).Seconds())
	}
}
