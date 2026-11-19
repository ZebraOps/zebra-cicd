package service

import "fmt"

// 部署任务状态常量。状态只允许经由 DeployService.updateTaskStatus 写入，
// 写入前按 taskStatusTransitions 显式校验迁移，避免非法流转（例如 SUCCESS 之后被改回 BUILDING）。
const (
	TaskStatusPending   = "PENDING"
	TaskStatusBuilding  = "BUILDING"
	TaskStatusPushing   = "PUSHING"
	TaskStatusDeploying = "DEPLOYING"
	TaskStatusSuccess   = "SUCCESS"
	TaskStatusFailed    = "FAILED"
	// TaskStatusCancelled 用户主动取消。终态，且允许从任何进行中状态进入。
	TaskStatusCancelled = "CANCELLED"
	// TaskStatusPendingApproval 生产环境待审批：任务已建但没入队，
	// 等另一个人批了才进构建。审批被拒/超时同样落到 CANCELLED。
	TaskStatusPendingApproval = "PENDING_APPROVAL"
)

// taskStatusTransitions 是显式状态迁移表：from -> 允许进入的 to。
//
// 表的来源是 ProcessDeploymentTask 的真实链路（internal/service/deployService.go）：
//
//	CreateTask            : 插入 PENDING（走 db.Create，不经 updateTaskStatus）
//	step1 updateTaskStatus: -> BUILDING        （PENDING/BUILDING/PUSHING/DEPLOYING/FAILED 都可能）
//	step2 jenkins 触发失败 : BUILDING  -> FAILED
//	step3 构建失败/超时    : BUILDING  -> FAILED
//	step4 开始推送        : BUILDING  -> PUSHING
//	step5 Harbor 校验失败  : PUSHING   -> FAILED
//	step6 开始部署        : PUSHING   -> DEPLOYING
//	step7 K8s 部署失败    : DEPLOYING -> FAILED
//	step8 部署成功        : DEPLOYING -> SUCCESS
//
// 其中 "-> BUILDING" 之所以对 PUSHING/DEPLOYING/FAILED 都开放，是因为 Asynq 失败重试会
// 从第一步重新执行整条流水线，而库里保留的是上次中断时的状态。以现有行为为准，不改造链路。
//
// SUCCESS 是终态：除幂等重复设置外不允许再迁移（ProcessDeploymentTask 另有 SUCCESS 短路）。
var taskStatusTransitions = map[string][]string{
	// PENDING -> FAILED：任务入队失败（Redis 不可用 / asynq 报错）时没有任何后续重试，
	// 必须能落到终态并留下原因，否则任务永远停在 PENDING，页面上看不出它根本没跑。
	// 进行中的三个状态都能被取消：卡住的任务得有出路，否则互斥锁会把整个环境锁死。
	TaskStatusPending:   {TaskStatusBuilding, TaskStatusFailed, TaskStatusCancelled},
	TaskStatusBuilding:  {TaskStatusPushing, TaskStatusFailed, TaskStatusCancelled},
	TaskStatusPushing:   {TaskStatusDeploying, TaskStatusFailed, TaskStatusBuilding, TaskStatusCancelled},
	TaskStatusDeploying: {TaskStatusSuccess, TaskStatusFailed, TaskStatusBuilding, TaskStatusCancelled},
	TaskStatusFailed:    {TaskStatusBuilding},
	TaskStatusSuccess:   {},
	TaskStatusCancelled: {},
	// 待审批只允许两条出路：批准 → PENDING（入队）、拒绝/超时 → CANCELLED。
	TaskStatusPendingApproval: {TaskStatusPending, TaskStatusCancelled},
}

// validateTaskStatusTransition 校验 from -> to 是否是合法迁移。
//
// 宽松策略（不打断现有 worker 链路）：
//   - from 为空（读不到当前状态）或未登记在迁移表里（历史数据/后续新增状态）时一律放行；
//   - to == from 视为幂等重复设置，放行；
//   - 只有 from 已登记、且 to 不在其允许集合内时才拒绝。
func validateTaskStatusTransition(from, to string) error {
	if from == "" {
		return nil
	}
	allowed, known := taskStatusTransitions[from]
	if !known {
		return nil
	}
	if to == from {
		return nil
	}
	for _, s := range allowed {
		if s == to {
			return nil
		}
	}
	return fmt.Errorf("非法状态迁移: %s -> %s", from, to)
}
