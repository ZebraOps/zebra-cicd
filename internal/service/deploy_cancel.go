package service

import (
	"fmt"
	"time"

	"github.com/ZebraOps/zebra-cicd/internal/model"
	"github.com/ZebraOps/zebra-cicd/pkg/log"
)

// CancelTask 用户主动取消一条进行中的任务。
//
// 为什么必须有它：任务卡住时（worker 崩了、Jenkins 挂了），互斥规则会把整个
// 「应用 × 环境」锁到 40 分钟僵死回收为止，用户没有任何干预手段。
//
// 这里的取消是「协作式」的：状态先落 CANCELLED，worker 在每个阶段边界和等待循环里
// 读到它就不再往下走。已完成的阶段不会被回退（例如镜像已经在 Harbor 里了），
// 这也是为什么取消后仍要检查集群现状。
func (s *DeployService) CancelTask(taskID uint, by string) error {
	var task model.DeployTask
	if err := s.db.First(&task, taskID).Error; err != nil {
		return fmt.Errorf("任务不存在: %w", err)
	}
	if !isActiveStatus(task.Status) {
		return fmt.Errorf("任务 #%d 已结束（%s），不能取消", task.ID, task.Status)
	}

	who := by
	if who == "" {
		who = "unknown"
	}
	if !s.applyTaskStatus(taskID, task.Status, TaskStatusCancelled, fmt.Sprintf("%s 取消了任务", who)) {
		return fmt.Errorf("任务 #%d 状态已变化，取消失败（请刷新后重试）", taskID)
	}
	log.S().Infof("Task %d: 被 %s 取消（原状态 %s）", taskID, who, task.Status)
	return nil
}

// isActiveStatus 是否处于「进行中」
func isActiveStatus(status string) bool {
	for _, st := range activeTaskStatuses {
		if st == status {
			return true
		}
	}
	return false
}

// cancelled 供流水线各阶段检查：用户取消了就别继续跑
func (s *DeployService) cancelled(taskID uint) bool {
	var t model.DeployTask
	if err := s.db.Select("status").First(&t, taskID).Error; err != nil {
		return false // 读不到就不打断（宁可跑完，也不要因为一次查询失败把任务半路掐死）
	}
	return t.Status == TaskStatusCancelled
}

// errCancelled 统一的中断错误，方便上层识别并保持 CANCELLED 状态不变
var errCancelled = fmt.Errorf("任务已被取消")

// VersionItem 版本历史里的一条（同应用同环境的一次成功发布）
type VersionItem struct {
	ID                 uint      `json:"id"`
	ImageTag           string    `json:"image_tag"`
	Operator           string    `json:"operator"`
	JenkinsBuildNumber int       `json:"jenkins_build_number"`
	FinishedAt         time.Time `json:"finished_at"`
}

// ListVersions 同「应用 × 环境」的成功版本时间线（新的在前），用于回滚到任意历史版本。
func (s *DeployService) ListVersions(taskID uint, limit int) ([]VersionItem, error) {
	var cur model.DeployTask
	if err := s.db.First(&cur, taskID).Error; err != nil {
		return nil, fmt.Errorf("任务不存在: %w", err)
	}
	if limit <= 0 || limit > 50 {
		limit = 20
	}

	var rows []model.DeployTask
	if err := s.db.Where("project_id = ? AND env_id = ? AND status = ?", cur.ProjectID, cur.EnvID, TaskStatusSuccess).
		Order("id DESC").Limit(limit).Find(&rows).Error; err != nil {
		return nil, err
	}

	items := make([]VersionItem, 0, len(rows))
	for _, r := range rows {
		items = append(items, VersionItem{
			ID: r.ID, ImageTag: r.ImageTag, Operator: r.Operator,
			JenkinsBuildNumber: r.JenkinsBuildNumber, FinishedAt: r.FinishedAt,
		})
	}
	return items, nil
}
