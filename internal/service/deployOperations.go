package service

import (
	"fmt"
	"time"

	"gorm.io/gorm"
)

// 部署类「操作流水」。
//
// 为什么需要它：重试 / 回滚 / 取消 / 重排 这些动作，接口只返回「已提交」，
// 任务本身的状态（PENDING→BUILDING→SUCCESS）反映的是"这次发布"的结果，
// 而不是"谁在什么时候点过重试"。于是验证规则没法回查——只能断言"接口返回 200"，
// 这是最弱的那种断言：动作被静默丢弃它也照样通过。
//
// 这里每发起一个部署类动作就落一条记录（成功与失败都落），并提供按任务/批次回查。
// 注意：它记录的是**用户发起的动作**，不替代 deploy_tasks 的任务状态。
type DeployOperation struct {
	ID       uint   `gorm:"primaryKey" json:"id"`
	Action   string `gorm:"size:32;index;comment:动作(deploy/batch/retry/rollback/cancel/redeploy/reorder/preview)" json:"action"`
	TaskID   uint   `gorm:"index;comment:相关任务ID" json:"task_id"`
	BatchID  string `gorm:"size:64;index;comment:批次ID" json:"batch_id"`
	Target   string `gorm:"size:255;comment:目标描述（应用/环境/镜像）" json:"target"`
	Operator string `gorm:"size:64;index;comment:发起人" json:"operator"`
	// accepted = 已受理；failed = 发起即失败（参数不对、越权、找不到目标）
	Status  string    `gorm:"size:16;index;comment:accepted/failed" json:"status"`
	Message string    `gorm:"size:512;comment:结果说明" json:"message"`
	CreatedAt time.Time `json:"created_at"`
}

func (DeployOperation) TableName() string { return "deploy_operations" }

// RecordOperation 落一条操作记录。
//
// 为什么不阻断主流程：操作流水是「审计与回查」用的附加信息，
// 写失败不应该让用户的发布动作失败。但失败必须留日志，否则流水静默缺记录比没有更危险。
func (s *DeployService) RecordOperation(op DeployOperation) {
	if s.db == nil {
		return
	}
	if op.Status == "" {
		op.Status = "accepted"
	}
	if err := s.db.Create(&op).Error; err != nil {
		// 用 fmt 而不是引入新日志依赖：这里只有一条，且调用点都在 handler 里
		fmt.Printf("[deploy-operation] 写入失败 action=%s task=%d batch=%s: %v\n",
			op.Action, op.TaskID, op.BatchID, err)
	}
}

// ListOperationsByTask 某个任务上发生过的所有动作（最新在前）
func (s *DeployService) ListOperationsByTask(taskID uint, limit int) ([]DeployOperation, error) {
	if s.db == nil {
		return nil, fmt.Errorf("平台数据库不可用")
	}
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	var rows []DeployOperation
	err := s.db.Where("task_id = ?", taskID).Order("id DESC").Limit(limit).Find(&rows).Error
	return rows, err
}

// ListOperationsByBatch 某个批次上发生过的所有动作（最新在前）
func (s *DeployService) ListOperationsByBatch(batchID string, limit int) ([]DeployOperation, error) {
	if s.db == nil {
		return nil, fmt.Errorf("平台数据库不可用")
	}
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	var rows []DeployOperation
	err := s.db.Where("batch_id = ?", batchID).Order("id DESC").Limit(limit).Find(&rows).Error
	return rows, err
}

// ListOperations 全局操作流水（可按动作、操作人过滤）
func (s *DeployService) ListOperations(action, operator string, limit int) ([]DeployOperation, error) {
	if s.db == nil {
		return nil, fmt.Errorf("平台数据库不可用")
	}
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	q := s.db.Model(&DeployOperation{}).Order("id DESC").Limit(limit)
	if action != "" {
		q = q.Where("action = ?", action)
	}
	if operator != "" {
		q = q.Where("operator = ?", operator)
	}
	var rows []DeployOperation
	err := q.Find(&rows).Error
	return rows, err
}

var _ = gorm.ErrRecordNotFound
