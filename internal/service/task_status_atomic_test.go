package service

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"testing"

	"gorm.io/driver/postgres"
	"gorm.io/gorm"
)

// recordingPool 是 gorm.ConnPool 的测试替身：不连数据库，只记录 UPDATE 语句，
// 并按 rows 返回受影响行数。C12 的关键分支正是「受影响行数为 0 时视为迁移被拒」，
// 只有能控制 RowsAffected 才能覆盖到。
type recordingPool struct {
	execSQL  []string
	execArgs [][]interface{}
	rows     int64
	execErr  error
}

func (p *recordingPool) PrepareContext(context.Context, string) (*sql.Stmt, error) {
	return nil, errors.New("test: PrepareContext 不应被调用")
}

func (p *recordingPool) ExecContext(_ context.Context, query string, args ...interface{}) (sql.Result, error) {
	p.execSQL = append(p.execSQL, query)
	p.execArgs = append(p.execArgs, args)
	if p.execErr != nil {
		return nil, p.execErr
	}
	return stubRowsResult(p.rows), nil
}

func (p *recordingPool) QueryContext(context.Context, string, ...interface{}) (*sql.Rows, error) {
	return nil, errors.New("test: QueryContext 不应被调用（条件更新走 ExecContext）")
}

func (p *recordingPool) QueryRowContext(context.Context, string, ...interface{}) *sql.Row {
	return nil
}

// lastSQL 返回最近一条 UPDATE 语句，没有则让测试直接失败。
// （C13 之后 applyTaskStatus 还会额外写一条 deploy_task_events 的 INSERT，
// 所以这里只认 UPDATE，避免把事件插入当成状态更新。）
func (p *recordingPool) lastSQL(t *testing.T) string {
	t.Helper()
	for i := len(p.execSQL) - 1; i >= 0; i-- {
		if strings.HasPrefix(strings.ToUpper(strings.TrimSpace(p.execSQL[i])), "UPDATE") {
			return p.execSQL[i]
		}
	}
	t.Fatalf("期望执行一条 UPDATE，实际没有；已执行: %v", p.execSQL)
	return ""
}

// countUpdateSQL 统计 UPDATE 语句条数（不含时间线事件 INSERT）。
func (p *recordingPool) countUpdateSQL() int {
	n := 0
	for _, q := range p.execSQL {
		if strings.HasPrefix(strings.ToUpper(strings.TrimSpace(q)), "UPDATE") {
			n++
		}
	}
	return n
}

type stubRowsResult int64

func (r stubRowsResult) LastInsertId() (int64, error) { return 0, nil }
func (r stubRowsResult) RowsAffected() (int64, error) { return int64(r), nil }

func newRecordingDB(t *testing.T, rows int64, execErr error) (*gorm.DB, *recordingPool) {
	t.Helper()

	pool := &recordingPool{rows: rows, execErr: execErr}
	db, err := gorm.Open(
		postgres.New(postgres.Config{Conn: pool}),
		&gorm.Config{DisableAutomaticPing: true},
	)
	if err != nil {
		t.Fatalf("构造 recording gorm 句柄失败: %v", err)
	}
	return db, pool
}

// TestApplyTaskStatus_ConditionalUpdate 覆盖 C12：
// 状态迁移的校验条件必须进入 UPDATE 的 WHERE（id + 旧状态），一次语句完成「校验+写入」，
// 受影响行数为 0 说明库里的状态已经变了，按迁移被拒处理，不覆盖别人的写入。
func TestApplyTaskStatus_ConditionalUpdate(t *testing.T) {
	t.Run("命中条件：写入成功", func(t *testing.T) {
		db, pool := newRecordingDB(t, 1, nil)
		svc := &DeployService{db: db}

		if ok := svc.applyTaskStatus(7, TaskStatusPending, TaskStatusBuilding, "开始Jenkins构建流程"); !ok {
			t.Fatal("条件命中的合法迁移应写入成功")
		}
		sqlText := pool.lastSQL(t)
		if !strings.Contains(sqlText, "id = $") || !strings.Contains(sqlText, "AND status = $") {
			t.Fatalf("UPDATE 未把旧状态作为条件（非原子）: %s", sqlText)
		}
		if got := pool.countUpdateSQL(); got != 1 {
			t.Fatalf("期望 1 次 UPDATE，实际 %d（SQL: %v）", got, pool.execSQL)
		}
	})

	t.Run("并发迁移已改状态：0 行受影响视为拒绝", func(t *testing.T) {
		db, pool := newRecordingDB(t, 0, nil)
		svc := &DeployService{db: db}

		if ok := svc.applyTaskStatus(7, TaskStatusBuilding, TaskStatusPushing, "开始推送镜像到Harbor"); ok {
			t.Fatal("受影响行数为 0 时必须视为迁移被拒，不能报告写入成功")
		}
		if sqlText := pool.lastSQL(t); !strings.Contains(sqlText, "AND status = $") {
			t.Fatalf("UPDATE 未带旧状态条件: %s", sqlText)
		}
	})

	t.Run("读不到当前状态：宽松策略只按 id 更新", func(t *testing.T) {
		db, pool := newRecordingDB(t, 1, nil)
		svc := &DeployService{db: db}

		if ok := svc.applyTaskStatus(7, "", TaskStatusBuilding, "开始Jenkins构建流程"); !ok {
			t.Fatal("读不到当前状态时应放行（不卡死 worker）")
		}
		sqlText := pool.lastSQL(t)
		if strings.Contains(sqlText, "AND status") {
			t.Fatalf("未知当前状态时不应带状态条件（否则必然 0 行）: %s", sqlText)
		}
	})

	t.Run("数据库报错：拒绝且不 panic", func(t *testing.T) {
		db, _ := newRecordingDB(t, 0, errors.New("test: connection reset"))
		svc := &DeployService{db: db}

		if ok := svc.applyTaskStatus(7, TaskStatusPending, TaskStatusBuilding, "开始Jenkins构建流程"); ok {
			t.Fatal("落库失败时必须返回 false")
		}
	})

	t.Run("非法迁移不落库", func(t *testing.T) {
		db, pool := newRecordingDB(t, 1, nil)
		svc := &DeployService{db: db}

		if ok := svc.applyTaskStatus(7, TaskStatusSuccess, TaskStatusBuilding, "SUCCESS 后不应再执行"); ok {
			t.Fatal("非法迁移应被拒绝")
		}
		if len(pool.execSQL) != 0 {
			t.Fatalf("非法迁移不应执行 UPDATE，实际执行了: %v", pool.execSQL)
		}
	})
}
