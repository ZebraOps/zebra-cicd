package service

import (
	"fmt"
	"time"

	"github.com/ZebraOps/zebra-cicd/internal/model"
	"github.com/ZebraOps/zebra-cicd/internal/platformconfig"
	"github.com/ZebraOps/zebra-cicd/pkg/log"
	"gorm.io/gorm"
)

// 生产环境发布审批。
//
// 为什么需要：dev/test 发错了重发一次就行，生产发错了是要回滚、要解释的。
// 平台能做的不是阻止人犯错，而是把「一个人就能把东西推到生产」变成
// 「至少两个人知道这件事」。
//
// 三个明确的规则（写在代码里，不靠流程文档）：
//   1. 谁批：能访问审批接口（RBAC 授权）**且不是发起人**的人 —— 自己批自己等于没闸门；
//   2. 多久失效：默认 30 分钟，超时自动拒绝（挂着不动的审批最容易顺手点通过）；
//   3. 审批期间任务状态 PENDING_APPROVAL，**不入队** —— 进了队列会占资源空等，
//      还会和「同应用同环境互斥」打架，把环境锁死。
const (
	ApprovalApproved = "approved"
	ApprovalRejected = "rejected"
	ApprovalExpired  = "expired"
	ApprovalPending  = "pending"
)

type DeployApproval struct {
	ID          uint       `gorm:"primaryKey" json:"id"`
	TaskID      uint       `gorm:"uniqueIndex;comment:任务ID" json:"task_id"`
	RequestedBy string     `gorm:"size:100;comment:发起人" json:"requested_by"`
	RequestedAt time.Time  `json:"requested_at"`
	ExpiresAt   time.Time  `json:"expires_at"`
	DecidedBy   string     `gorm:"size:100;comment:审批人" json:"decided_by"`
	DecidedAt   *time.Time `json:"decided_at"`
	Decision    string     `gorm:"size:16;index;comment:pending/approved/rejected/expired" json:"decision"`
	Reason      string     `gorm:"size:512;comment:拒绝原因" json:"reason"`
}

func (DeployApproval) TableName() string { return "deploy_approvals" }

// approvalWindow 审批有效期，默认 30 分钟，可通过平台配置调。
func approvalWindow() time.Duration {
	if m := platformconfig.Int("cicd.approval.timeout_minutes", 30); m > 0 {
		return time.Duration(m) * time.Minute
	}
	return 30 * time.Minute
}

// isProdEnv 环境是不是生产：按 environments.type = prod 判断。
// 不用名字匹配（「生产环境」「prod」「线上」都可能），名字会改，type 不会。
func (s *DeployService) isProdEnv(envID uint) bool {
	if s.db == nil {
		return false
	}
	var env model.Environment
	if err := s.db.First(&env, envID).Error; err != nil {
		return false
	}
	return env.Type == "prod"
}

// requestApproval 任务已落库后调用：把任务置为待审批并建一条审批单，不入队。
func (s *DeployService) requestApproval(t *model.DeployTask) error {
	deadline := time.Now().Add(approvalWindow())
	appr := DeployApproval{
		TaskID: t.ID, RequestedBy: t.Operator, RequestedAt: time.Now(),
		ExpiresAt: deadline, Decision: ApprovalPending,
	}
	if err := s.db.Create(&appr).Error; err != nil {
		return fmt.Errorf("创建审批单失败: %w", err)
	}
	if err := s.db.Model(&model.DeployTask{}).Where("id = ?", t.ID).
		Updates(map[string]any{
			"status":  TaskStatusPendingApproval,
			"message": fmt.Sprintf("生产环境发布待审批（发起人 %s，%s 前有效）", t.Operator, deadline.Format("15:04")),
		}).Error; err != nil {
		return fmt.Errorf("置为待审批失败: %w", err)
	}
	_ = s.db.Exec(
		`INSERT INTO deploy_task_events (task_id, "from", "to", message, created_at) VALUES (?, ?, ?, ?, ?)`,
		t.ID, TaskStatusPending, TaskStatusPendingApproval,
		"进入生产审批：另一名有权限的同事批准后才会开始构建", time.Now(),
	).Error
	t.Status = TaskStatusPendingApproval
	t.Message = "生产环境发布待审批"
	go s.notifyTaskFinished(t.ID)   // 审批请求也推一条：等人来看才有意义
	return nil
}

// DecideApproval 批准或拒绝。
// 返回错误时任务状态不变（调用方据此回 400 并原样展示原因）。
func (s *DeployService) DecideApproval(taskID uint, approver string, approve bool, reason string) error {
	if s.db == nil {
		return fmt.Errorf("平台数据库不可用")
	}
	var appr DeployApproval
	if err := s.db.Where("task_id = ?", taskID).First(&appr).Error; err != nil {
		return fmt.Errorf("找不到该任务的审批单")
	}
	if appr.Decision != ApprovalPending {
		return fmt.Errorf("该审批已处理（%s）", appr.Decision)
	}
	if time.Now().After(appr.ExpiresAt) {
		return fmt.Errorf("审批已过期（%s），请重新发起", appr.ExpiresAt.Format("15:04"))
	}
	if approver == appr.RequestedBy {
		return fmt.Errorf("不能审批自己发起的发布（发起人 %s）", appr.RequestedBy)
	}

	now := time.Now()
	decision := ApprovalRejected
	if approve {
		decision = ApprovalApproved
	}
	if err := s.db.Model(&DeployApproval{}).Where("id = ?", appr.ID).Updates(map[string]any{
		"decision": decision, "decided_by": approver, "decided_at": now, "reason": reason,
	}).Error; err != nil {
		return fmt.Errorf("写入审批结果失败: %w", err)
	}

	if !approve {
		msg := "生产发布审批被拒绝"
		if reason != "" {
			msg += "：" + reason
		}
		s.applyTaskStatus(taskID, TaskStatusPendingApproval, TaskStatusCancelled, msg)
		go s.notifyTaskFinished(taskID)
		return nil
	}

	if !s.applyTaskStatus(taskID, TaskStatusPendingApproval, TaskStatusPending,
		fmt.Sprintf("生产发布已由 %s 批准，进入队列", approver)) {
		return fmt.Errorf("任务状态已变化（可能已被取消），请刷新后再试")
	}
	go s.notifyTaskFinished(taskID)
	return s.enqueueOrFail(taskID)
}

// ListApprovals 待审批列表（decision=pending 且未过期）
func (s *DeployService) ListApprovals(status string) ([]DeployApproval, error) {
	if s.db == nil {
		return nil, fmt.Errorf("平台数据库不可用")
	}
	q := s.db.Model(&DeployApproval{}).Order("id DESC").Limit(200)
	if status == "" {
		q = q.Where("decision = ?", ApprovalPending)
	} else {
		q = q.Where("decision = ?", status)
	}
	var rows []DeployApproval
	err := q.Find(&rows).Error
	return rows, err
}

// GetApproval 单个任务的审批单（任务详情里展示谁发起的、还剩多久）
func (s *DeployService) GetApproval(taskID uint) (*DeployApproval, error) {
	if s.db == nil {
		return nil, fmt.Errorf("平台数据库不可用")
	}
	var appr DeployApproval
	if err := s.db.Where("task_id = ?", taskID).First(&appr).Error; err != nil {
		if err == gorm.ErrRecordNotFound {
			return nil, nil
		}
		return nil, err
	}
	return &appr, nil
}

// ExpireOverdueApprovals 把超时的审批自动拒绝。由后台 sweeper 每分钟调用。
//
// 必须真的落库改状态：只在前端显示「已过期」而任务还挂在 PENDING_APPROVAL，
// 会把「同应用同环境互斥」永久占住，等于整个环境发不出去。
func (s *DeployService) ExpireOverdueApprovals() int {
	if s.db == nil {
		return 0
	}
	var overdue []DeployApproval
	if err := s.db.Where("decision = ? AND expires_at < ?", ApprovalPending, time.Now()).
		Limit(100).Find(&overdue).Error; err != nil {
		log.S().Warnf("扫描过期审批失败: %v", err)
		return 0
	}
	n := 0
	for _, a := range overdue {
		now := time.Now()
		if err := s.db.Model(&DeployApproval{}).Where("id = ? AND decision = ?", a.ID, ApprovalPending).
			Updates(map[string]any{
				"decision": ApprovalExpired, "decided_at": now,
				"reason": "超过审批有效期未处理，自动拒绝",
			}).Error; err != nil {
			log.S().Warnf("标记审批 %d 过期失败: %v", a.ID, err)
			continue
		}
		s.applyTaskStatus(a.TaskID, TaskStatusPendingApproval, TaskStatusCancelled,
			"审批超时未处理，已自动拒绝（可重新发起）")
		n++
	}
	if n > 0 {
		log.S().Infof("自动拒绝了 %d 条超时审批", n)
	}
	return n
}
