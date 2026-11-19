package service

import (
	"strings"
	"testing"
)

// TestValidateTaskStatusTransition 覆盖 C9 状态机：
// 合法迁移通过、非法迁移被拒、幂等重复设置通过、未登记状态宽松放行。
func TestValidateTaskStatusTransition(t *testing.T) {
	cases := []struct {
		name    string
		from    string
		to      string
		wantErr bool
	}{
		// ---- ProcessDeploymentTask 现有链路（必须全部通过）----
		{name: "PENDING -> BUILDING", from: TaskStatusPending, to: TaskStatusBuilding},
		// 入队失败（Redis/asynq 报错）直接落 FAILED，没有后续重试
		{name: "PENDING -> FAILED（入队失败）", from: TaskStatusPending, to: TaskStatusFailed},
		{name: "BUILDING -> PUSHING", from: TaskStatusBuilding, to: TaskStatusPushing},
		{name: "PUSHING -> DEPLOYING", from: TaskStatusPushing, to: TaskStatusDeploying},
		{name: "DEPLOYING -> SUCCESS", from: TaskStatusDeploying, to: TaskStatusSuccess},
		{name: "BUILDING -> FAILED", from: TaskStatusBuilding, to: TaskStatusFailed},
		{name: "PUSHING -> FAILED", from: TaskStatusPushing, to: TaskStatusFailed},
		{name: "DEPLOYING -> FAILED", from: TaskStatusDeploying, to: TaskStatusFailed},

		// ---- Asynq 重试链路：任何非 SUCCESS 状态都会回到第一步 BUILDING ----
		{name: "重试 FAILED -> BUILDING", from: TaskStatusFailed, to: TaskStatusBuilding},
		{name: "重试 PUSHING -> BUILDING", from: TaskStatusPushing, to: TaskStatusBuilding},
		{name: "重试 DEPLOYING -> BUILDING", from: TaskStatusDeploying, to: TaskStatusBuilding},
		{name: "重试 BUILDING -> BUILDING", from: TaskStatusBuilding, to: TaskStatusBuilding},

		// ---- 幂等重复设置 ----
		{name: "幂等 PENDING -> PENDING", from: TaskStatusPending, to: TaskStatusPending},
		{name: "幂等 SUCCESS -> SUCCESS", from: TaskStatusSuccess, to: TaskStatusSuccess},
		{name: "幂等 FAILED -> FAILED", from: TaskStatusFailed, to: TaskStatusFailed},

		// ---- 非法迁移 ----
		{name: "SUCCESS 是终态，不能回退到 BUILDING", from: TaskStatusSuccess, to: TaskStatusBuilding, wantErr: true},
		{name: "SUCCESS 不能改写成 FAILED", from: TaskStatusSuccess, to: TaskStatusFailed, wantErr: true},
		{name: "不允许跳过 PUSHING 直接 DEPLOYING", from: TaskStatusBuilding, to: TaskStatusDeploying, wantErr: true},
		{name: "不允许跳过 BUILDING 直接 SUCCESS", from: TaskStatusPending, to: TaskStatusSuccess, wantErr: true},
		{name: "PUSHING 不能直接 SUCCESS", from: TaskStatusPushing, to: TaskStatusSuccess, wantErr: true},

		{name: "FAILED 不能直接 SUCCESS", from: TaskStatusFailed, to: TaskStatusSuccess, wantErr: true},

		// ---- 宽松策略：读不到/未登记的状态放行，不卡死 worker ----
		{name: "空 from 放行", from: "", to: TaskStatusBuilding},
		{name: "历史状态放行", from: "CANCELED", to: TaskStatusBuilding},
		{name: "历史状态去任意状态放行", from: "LEGACY_STATE", to: TaskStatusSuccess},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := validateTaskStatusTransition(tc.from, tc.to)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("%s -> %s 期望被拒绝，实际通过", tc.from, tc.to)
				}
				if !strings.Contains(err.Error(), "非法状态迁移") {
					t.Fatalf("错误 = %q, 应包含「非法状态迁移」", err.Error())
				}
				if !strings.Contains(err.Error(), tc.from) || !strings.Contains(err.Error(), tc.to) {
					t.Fatalf("错误 = %q, 应同时包含 from/to", err.Error())
				}
				return
			}
			if err != nil {
				t.Fatalf("%s -> %s 期望通过，实际错误: %v", tc.from, tc.to, err)
			}
		})
	}
}

// TestTaskStatusTransitions_TableSanity 保证迁移表里只出现上面登记的状态常量，
// 避免打错字导致某个状态被当成「未登记状态」而永久宽松放行。
func TestTaskStatusTransitions_TableSanity(t *testing.T) {
	known := map[string]bool{
		TaskStatusPending:   true,
		TaskStatusBuilding:  true,
		TaskStatusPushing:   true,
		TaskStatusDeploying: true,
		TaskStatusSuccess:   true,
		TaskStatusFailed:    true,
		TaskStatusCancelled: true,
		TaskStatusPendingApproval: true,
	}

	if len(taskStatusTransitions) != len(known) {
		t.Fatalf("迁移表登记了 %d 个 from 状态，want %d（每个状态都显式登记）", len(taskStatusTransitions), len(known))
	}
	for from, tos := range taskStatusTransitions {
		if !known[from] {
			t.Errorf("迁移表出现未定义状态 from=%q", from)
		}
		for _, to := range tos {
			if !known[to] {
				t.Errorf("迁移表出现未定义状态 %s -> %q", from, to)
			}
		}
	}
	// SUCCESS 是终态，表里不应登记任何后继状态
	if got := taskStatusTransitions[TaskStatusSuccess]; len(got) != 0 {
		t.Errorf("SUCCESS 的后继 = %v, 应为空（终态）", got)
	}
}

// TestUpdateTaskStatus_TransitionGuard 覆盖唯一写入口 applyTaskStatus：
// 非法迁移拒绝、合法迁移通过、幂等重复设置通过。
// 用 recordingPool 替身（RowsAffected=1）：C12 起 0 行受影响会被判为并发迁移被拒，
// dry-run 句柄恒为 0 行，无法区分「条件未命中」和「正常写入」。
func TestUpdateTaskStatus_TransitionGuard(t *testing.T) {
	db, _ := newRecordingDB(t, 1, nil)
	svc := &DeployService{db: db}

	t.Run("非法跳转被拒", func(t *testing.T) {
		if ok := svc.applyTaskStatus(1, TaskStatusSuccess, TaskStatusBuilding, "SUCCESS 后不应再执行"); ok {
			t.Fatal("SUCCESS -> BUILDING 应被拒绝，实际写入成功")
		}
	})

	t.Run("合法跳转通过", func(t *testing.T) {
		if ok := svc.applyTaskStatus(1, TaskStatusPending, TaskStatusBuilding, "开始Jenkins构建流程"); !ok {
			t.Fatal("PENDING -> BUILDING 应放行，实际被拒绝")
		}
	})

	t.Run("幂等重复设置通过", func(t *testing.T) {
		if ok := svc.applyTaskStatus(1, TaskStatusBuilding, TaskStatusBuilding, "重复设置同状态"); !ok {
			t.Fatal("BUILDING -> BUILDING 应放行，实际被拒绝")
		}
	})
}

// TestUpdateTaskStatus_UnknownCurrentStateLenient 覆盖「读不到当前状态」的宽松路径：
// dry-run 下查询拿不到行，currentTaskStatus 返回空串，updateTaskStatus 不得 panic 也不得中断链路。
func TestUpdateTaskStatus_UnknownCurrentStateLenient(t *testing.T) {
	svc := &DeployService{db: newDryRunDB(t)}

	if got := svc.currentTaskStatus(42); got != "" {
		t.Fatalf("currentTaskStatus = %q, want 空串（读不到状态）", got)
	}
	// 不应 panic；空串 from 在校验中放行
	svc.updateTaskStatus(42, TaskStatusBuilding, "开始Jenkins构建流程")
}
