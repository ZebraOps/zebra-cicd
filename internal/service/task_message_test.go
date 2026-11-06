package service

import (
	"strings"
	"testing"
	"time"
)

// TestApplyTaskStatus_PersistsMessageAndEvent 覆盖 C13：
// 失败原因必须落进 deploy_tasks.message，并且每次状态迁移都要写一条
// deploy_task_events，否则详情页的时间线是空的。
func TestApplyTaskStatus_PersistsMessageAndEvent(t *testing.T) {
	db, pool := newRecordingDB(t, 1, nil)
	svc := &DeployService{db: db}

	const msg = "Harbor镜像验证失败: harbor API error: status=401, url=http://harbor/api/v2/x/tags"
	ok := svc.applyTaskStatus(7, TaskStatusBuilding, TaskStatusFailed, msg)
	if !ok {
		t.Fatal("期望迁移成功，实际被拒")
	}

	var updateSQL string
	var updateArgs []interface{}
	var eventSQL string
	var eventArgs []interface{}
	for i, q := range pool.execSQL {
		switch {
		case strings.HasPrefix(strings.ToUpper(strings.TrimSpace(q)), "UPDATE"):
			updateSQL, updateArgs = q, pool.execArgs[i]
		case strings.Contains(q, "deploy_task_events"):
			eventSQL, eventArgs = q, pool.execArgs[i]
		}
	}

	if updateSQL == "" {
		t.Fatalf("没有执行 UPDATE；实际 SQL: %v", pool.execSQL)
	}
	// message 必须出现在 SET 子句里
	if !strings.Contains(updateSQL, `"message"`) {
		t.Errorf("UPDATE 没有写 message 列: %s", updateSQL)
	}
	if !containsArg(updateArgs, msg) {
		t.Errorf("UPDATE 参数里没有失败原因，args=%v", updateArgs)
	}
	// 状态本身也要写
	if !containsArg(updateArgs, TaskStatusFailed) {
		t.Errorf("UPDATE 参数里没有目标状态，args=%v", updateArgs)
	}

	if eventSQL == "" {
		t.Fatalf("没有写入 deploy_task_events；实际 SQL: %v", pool.execSQL)
	}
	for _, want := range []string{"task_id", `"from"`, `"to"`, "message"} {
		if !strings.Contains(eventSQL, want) {
			t.Errorf("事件 INSERT 缺少列 %s: %s", want, eventSQL)
		}
	}
	// from/to/message 都要按顺序落进去（幂等重复设置 from==to 时也要记）
	wantArgs := []interface{}{uint(7), TaskStatusBuilding, TaskStatusFailed, msg}
	if len(eventArgs) < len(wantArgs) {
		t.Fatalf("事件参数不足: %v", eventArgs)
	}
	for i, w := range wantArgs {
		if eventArgs[i] != w {
			t.Errorf("事件参数[%d] = %v, 期望 %v", i, eventArgs[i], w)
		}
	}
	if ts, ok := eventArgs[len(eventArgs)-1].(time.Time); !ok || ts.IsZero() {
		t.Errorf("事件时间戳缺失: %v", eventArgs[len(eventArgs)-1])
	}
}

// TestApplyTaskStatus_RejectedTransitionWritesNothing 确认被状态机拒绝的迁移
// 既不改库也不写事件——否则时间线里会出现一段「没真正发生的」状态。
func TestApplyTaskStatus_RejectedTransitionWritesNothing(t *testing.T) {
	db, pool := newRecordingDB(t, 1, nil)
	svc := &DeployService{db: db}

	if ok := svc.applyTaskStatus(9, TaskStatusSuccess, TaskStatusBuilding, "重试"); ok {
		t.Fatal("SUCCESS -> BUILDING 应被拒绝")
	}
	if len(pool.execSQL) != 0 {
		t.Fatalf("被拒绝的迁移不应写任何 SQL，实际: %v", pool.execSQL)
	}
}

// TestApplyTaskStatus_ConditionalUpdateRejected 确认 C12 的条件更新未命中时
// 既不写事件、也不返回成功。
func TestApplyTaskStatus_ConditionalUpdateRejected(t *testing.T) {
	db, pool := newRecordingDB(t, 0, nil)
	svc := &DeployService{db: db}

	if ok := svc.applyTaskStatus(9, TaskStatusBuilding, TaskStatusPushing, "开始推送"); ok {
		t.Fatal("条件更新 0 行时不应返回成功")
	}
	for _, q := range pool.execSQL {
		if strings.Contains(q, "deploy_task_events") {
			t.Fatalf("状态没更新成功却写了事件: %s", q)
		}
	}
}

func containsArg(args []interface{}, want string) bool {
	for _, a := range args {
		if s, ok := a.(string); ok && s == want {
			return true
		}
	}
	return false
}

// TestApplyTaskStatus_ClearsFinishedAtOnRetry 覆盖「状态回到进行中」时清结束时间：
// Asynq 重试会把任务从 FAILED 拉回 BUILDING，如果不清 finished_at，
// 列表上就会出现「构建中 + 有结束时间」这种自相矛盾的行。
func TestApplyTaskStatus_ClearsFinishedAtOnRetry(t *testing.T) {
	db, pool := newRecordingDB(t, 1, nil)
	svc := &DeployService{db: db}

	if ok := svc.applyTaskStatus(9, TaskStatusFailed, TaskStatusBuilding, "重试：开始Jenkins构建流程"); !ok {
		t.Fatal("FAILED -> BUILDING 应放行")
	}

	var updateSQL string
	var updateArgs []interface{}
	for i, q := range pool.execSQL {
		if strings.HasPrefix(strings.ToUpper(strings.TrimSpace(q)), "UPDATE") {
			updateSQL, updateArgs = q, pool.execArgs[i]
		}
	}
	if !strings.Contains(updateSQL, `"finished_at"`) {
		t.Fatalf("重试时应把 finished_at 一起写（清空），实际 SQL: %s", updateSQL)
	}
	var cleared bool
	for _, a := range updateArgs {
		if a == nil {
			cleared = true
		}
	}
	if !cleared {
		t.Errorf("finished_at 应写 NULL，实际参数: %v", updateArgs)
	}
}
