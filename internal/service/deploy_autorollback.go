package service

import (
	"fmt"

	"github.com/ZebraOps/zebra-cicd/internal/model"
	"github.com/ZebraOps/zebra-cicd/pkg/log"
)

// shouldAutoRollback 纯判定，方便单测：什么情况下该自动回滚。
//
// 三个条件必须同时成立：
//  1. 部署配置里打开了 auto_rollback_on_failure（默认关，用户自己决定）
//  2. 这条任务本身不是回滚任务 —— 否则回滚失败会再回滚，套娃
//  3. 任务存在（防御）
func shouldAutoRollback(task *model.DeployTask, cfg *model.ApplicationDeployment) bool {
	if task == nil {
		return false
	}
	if task.RollbackFrom > 0 {
		return false
	}
	if cfg == nil || !cfg.AutoRollbackOnFailure {
		return false
	}
	return true
}

// maybeAutoRollback 部署失败后按配置自动回滚到上一个成功版本。
//
// 调用前任务必须已经落 FAILED：互斥规则会挡住「有进行中任务」时的建单。
func (s *DeployService) maybeAutoRollback(task *model.DeployTask, failMsg string) {
	cfg := s.deployConfigFor(task.ProjectID, task.EnvID)
	if !shouldAutoRollback(task, cfg) {
		return
	}

	prev, err := s.PreviousSuccessFor(task.ID)
	if err != nil || prev == nil {
		s.updateTaskMessage(task.ID, failMsg+"（未自动回滚：找不到可回退的成功版本）")
		return
	}

	rb, err := s.RollbackTask(prev.ID, "system(auto-rollback)")
	if err != nil {
		s.updateTaskMessage(task.ID, fmt.Sprintf("%s（自动回滚失败：%v）", failMsg, err))
		return
	}

	s.updateTaskMessage(task.ID, fmt.Sprintf("%s；已自动回滚到 #%d（镜像 %s），回滚任务 #%d",
		failMsg, prev.ID, prev.ImageTag, rb.ID))
	log.S().Infof("Task %d: 部署失败，已自动回滚到任务 #%d（镜像 %s），新任务 #%d",
		task.ID, prev.ID, prev.ImageTag, rb.ID)
}
