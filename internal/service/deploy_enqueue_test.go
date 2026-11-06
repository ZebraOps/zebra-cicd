package service

import (
	"errors"
	"strings"
	"testing"
)

// failingEnqueuer 模拟「Redis 挂了 / asynq 报错」。
type failingEnqueuer struct {
	err error
}

func (f failingEnqueuer) EnqueueDeployTask(uint) error { return f.err }

// okEnqueuer 记录是否真的被调用。
type okEnqueuer struct {
	calls int
}

func (o *okEnqueuer) EnqueueDeployTask(uint) error { o.calls++; return nil }

// TestEnqueueOrFail_MarksTaskFailed 覆盖「入队失败」：
// 之前 CreateTask 只把错误返回给调用方，任务行留在 PENDING 再也不动，
// 页面上显示「等待中」，用户以为还在排队。
func TestEnqueueOrFail_MarksTaskFailed(t *testing.T) {
	db, pool := newRecordingDB(t, 1, nil)
	svc := &DeployService{
		db:          db,
		queueClient: failingEnqueuer{err: errors.New("redis: connection refused")},
	}

	err := svc.enqueueOrFail(11)
	if err == nil {
		t.Fatal("入队失败必须返回错误")
	}
	if !strings.Contains(err.Error(), "入队失败") {
		t.Errorf("错误信息应说明是入队失败，实际: %v", err)
	}

	updateSQL := pool.lastSQL(t)
	if !strings.Contains(updateSQL, "status") || !strings.Contains(updateSQL, `"message"`) {
		t.Fatalf("应把状态和原因一起写库: %s", updateSQL)
	}

	var sawFailed, sawReason bool
	for _, a := range pool.execArgs[0] {
		if s, ok := a.(string); ok {
			if s == TaskStatusFailed {
				sawFailed = true
			}
			if strings.Contains(s, "入队失败（队列不可用）") {
				sawReason = true
			}
		}
	}
	if !sawFailed {
		t.Error("状态应写为 FAILED")
	}
	if !sawReason {
		t.Error("原因里要写清是入队失败，而不是留空")
	}

	// 时间线也要有这条
	var sawEvent bool
	for _, q := range pool.execSQL {
		if strings.Contains(q, "deploy_task_events") {
			sawEvent = true
		}
	}
	if !sawEvent {
		t.Error("应在时间线里留下一条失败事件")
	}
}

// TestEnqueueOrFail_Success 确认正常入队时不写任何状态（保持 PENDING，等 worker 推进）。
func TestEnqueueOrFail_Success(t *testing.T) {
	db, pool := newRecordingDB(t, 1, nil)
	q := &okEnqueuer{}
	svc := &DeployService{db: db, queueClient: q}

	if err := svc.enqueueOrFail(12); err != nil {
		t.Fatalf("正常入队不应报错: %v", err)
	}
	if q.calls != 1 {
		t.Errorf("入队应被调用 1 次，实际 %d", q.calls)
	}
	if len(pool.execSQL) != 0 {
		t.Errorf("成功入队不应改库，实际执行: %v", pool.execSQL)
	}
}

// TestEnqueueOrFail_NilQueue 确认没配队列时（本地单测/降级场景）不 panic。
func TestEnqueueOrFail_NilQueue(t *testing.T) {
	svc := &DeployService{}
	if err := svc.enqueueOrFail(13); err != nil {
		t.Fatalf("队列为空时应安静返回: %v", err)
	}
}
