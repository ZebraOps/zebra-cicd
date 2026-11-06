package service

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	gormlogger "gorm.io/gorm/logger"
)

// sqlCapture 是一个 gorm logger，用来在 DryRun 模式下收集生成的 SQL。
// 发布中心的列表接口要能按状态/应用/环境筛选，这些都是「拼 SQL」的正确性问题，
// 只断言「没报错」是测不出来的。
type sqlCapture struct {
	mu   sync.Mutex
	stmt []string
}

func (l *sqlCapture) LogMode(gormlogger.LogLevel) gormlogger.Interface { return l }
func (l *sqlCapture) Info(context.Context, string, ...interface{})     {}
func (l *sqlCapture) Warn(context.Context, string, ...interface{})     {}
func (l *sqlCapture) Error(context.Context, string, ...interface{})    {}
func (l *sqlCapture) Trace(_ context.Context, _ time.Time, fc func() (string, int64), _ error) {
	sql, _ := fc()
	l.mu.Lock()
	l.stmt = append(l.stmt, sql)
	l.mu.Unlock()
}

func (l *sqlCapture) find(substr string) string {
	l.mu.Lock()
	defer l.mu.Unlock()
	for _, s := range l.stmt {
		if strings.Contains(s, substr) {
			return s
		}
	}
	return ""
}

func (l *sqlCapture) all() []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	out := make([]string, len(l.stmt))
	copy(out, l.stmt)
	return out
}

func newCaptureDB(t *testing.T) (*gorm.DB, *sqlCapture) {
	t.Helper()
	cap := &sqlCapture{}
	db, err := gorm.Open(
		postgres.New(postgres.Config{DSN: "host=127.0.0.1 user=test dbname=test sslmode=disable"}),
		&gorm.Config{
			DryRun:               true,
			DisableAutomaticPing: true,
			Logger:               cap,
		},
	)
	if err != nil {
		t.Fatalf("构造 DryRun gorm 句柄失败: %v", err)
	}
	return db, cap
}

// TestListTasks_BuildsFilters 覆盖发布中心列表的筛选条件与排序分页。
func TestListTasks_BuildsFilters(t *testing.T) {
	db, cap := newCaptureDB(t)
	svc := &DeployService{db: db}

	tasks, total, err := svc.ListTasks("FAILED", 3, 5, 2, 20)
	if err != nil {
		t.Fatalf("ListTasks 报错: %v", err)
	}
	if total != 0 || len(tasks) != 0 {
		t.Fatalf("DryRun 下应为空结果，实际 total=%d len=%d", total, len(tasks))
	}

	countSQL := cap.find("count(*)")
	if countSQL == "" {
		t.Fatalf("没有发出 COUNT 查询；实际 SQL: %v", cap.all())
	}
	// 注意：DryRun 的 logger 拿到的是已经内联了参数值的 SQL（不是 $1 占位符），
	// 所以这里断言具体值，反而更容易看出筛选条件有没有真的带上。
	for _, want := range []string{"status = 'FAILED'", "project_id = 3", "env_id = 5"} {
		if !strings.Contains(countSQL, want) {
			t.Errorf("COUNT 缺少筛选条件 %q: %s", want, countSQL)
		}
	}

	listSQL := cap.find("ORDER BY id DESC")
	if listSQL == "" {
		t.Fatalf("列表查询没有按 id 倒序；实际 SQL: %v", cap.all())
	}
	for _, want := range []string{"status = 'FAILED'", "project_id = 3", "env_id = 5", "LIMIT 20", "OFFSET 20"} {
		if !strings.Contains(listSQL, want) {
			t.Errorf("列表查询缺少 %q: %s", want, listSQL)
		}
	}
}

// TestListTasks_NoFilters 确认不传筛选条件时不带 WHERE（否则会莫名其妙查不到数据）。
func TestListTasks_NoFilters(t *testing.T) {
	db, cap := newCaptureDB(t)
	svc := &DeployService{db: db}

	if _, _, err := svc.ListTasks("", 0, 0, 1, 10); err != nil {
		t.Fatalf("ListTasks 报错: %v", err)
	}
	listSQL := cap.find("ORDER BY id DESC")
	if listSQL == "" {
		t.Fatalf("列表查询没有生成；实际 SQL: %v", cap.all())
	}
	for _, unwanted := range []string{"status =", "project_id =", "env_id ="} {
		if strings.Contains(listSQL, unwanted) {
			t.Errorf("没有筛选条件时不应出现 %q: %s", unwanted, listSQL)
		}
	}
}

// TestListTasks_ClampsNegativePage 确认非法页码不会算出负 OFFSET（Postgres 会直接报错）。
func TestListTasks_ClampsNegativePage(t *testing.T) {
	db, cap := newCaptureDB(t)
	svc := &DeployService{db: db}

	if _, _, err := svc.ListTasks("", 0, 0, 0, 10); err != nil {
		// handler 层会把 page<=0 归一到 1；这里直接调 service 传 0，
		// 只要不 panic/不报数据库错误即可（OFFSET 0 或负数都不该崩）。
		t.Fatalf("page=0 不应报错: %v", err)
	}
	listSQL := cap.find("ORDER BY id DESC")
	if strings.Contains(listSQL, "OFFSET") && strings.Contains(listSQL, "OFFSET -") {
		t.Errorf("OFFSET 不应为负: %s", listSQL)
	}
}

// TestGetTaskEvents_OrderedAsc 确认时间线按发生顺序返回（from 空 → 每一步）。
func TestGetTaskEvents_OrderedAsc(t *testing.T) {
	db, cap := newCaptureDB(t)
	svc := &DeployService{db: db}

	events, err := svc.GetTaskEvents(42)
	if err != nil {
		t.Fatalf("GetTaskEvents 报错: %v", err)
	}
	if len(events) != 0 {
		t.Fatalf("DryRun 下应为空，实际 %d 条", len(events))
	}
	sqlText := cap.find("deploy_task_events")
	if sqlText == "" {
		t.Fatalf("没有查询 deploy_task_events；实际 SQL: %v", cap.all())
	}
	if !strings.Contains(sqlText, "task_id = 42") {
		t.Errorf("没有按 task_id 过滤: %s", sqlText)
	}
	if !strings.Contains(strings.ToUpper(sqlText), "ORDER BY ID ASC") {
		t.Errorf("时间线未按 id 升序: %s", sqlText)
	}
}
