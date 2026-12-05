package service

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"testing"

	"github.com/ZebraOps/zebra-cicd/internal/types"
	"github.com/ZebraOps/zebra-cicd/pkg/log"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
)

// TestMain 初始化全局日志（pkg/log 未初始化时 S() 返回 nil，被日志调用点解引用会 panic）。
func TestMain(m *testing.M) {
	if err := log.InitWithConfig(types.LoggingConfig{
		Level:       "error",
		Encoding:    "console",
		OutputPaths: []string{"stdout"},
	}); err != nil {
		panic("init logger: " + err.Error())
	}

	code := m.Run()
	log.Sync()
	os.Exit(code)
}

// failingConn 是一个永远失败的 database/sql 连接池实现，不建立任何网络连接。
type failingConn struct {
	err error
}

func (c failingConn) PrepareContext(_ context.Context, _ string) (*sql.Stmt, error) {
	return nil, c.err
}

func (c failingConn) ExecContext(_ context.Context, _ string, _ ...interface{}) (sql.Result, error) {
	return nil, c.err
}

func (c failingConn) QueryContext(_ context.Context, _ string, _ ...interface{}) (*sql.Rows, error) {
	return nil, c.err
}

func (c failingConn) QueryRowContext(_ context.Context, _ string, _ ...interface{}) *sql.Row {
	// 生产代码未使用 Row()，这里返回 nil 即可；一旦被使用会立刻 panic 暴露出来。
	return nil
}

// newFailingDB 返回一个所有查询都返回 errDBUnavailable 的 GORM 句柄。
// 用的是 stub ConnPool，不连 PostgreSQL，用于覆盖"取数失败"分支。
func newFailingDB(t *testing.T) *gorm.DB {
	t.Helper()

	db, err := gorm.Open(
		postgres.New(postgres.Config{Conn: failingConn{err: errDBUnavailable}}),
		&gorm.Config{DisableAutomaticPing: true},
	)
	if err != nil {
		t.Fatalf("构造 failing gorm 句柄失败: %v", err)
	}
	return db
}

var errDBUnavailable = errors.New("test: database unavailable")

// newDryRunDB 返回一个"只拼 SQL、不执行"的 GORM 句柄：
// sql.Open 惰性、DisableAutomaticPing 关闭 Open 时的 Ping、DryRun 跳过执行。
// 注意：DryRun 下查询不报错，返回的是零值模型，适合覆盖"查到了空对象"的分支。
func newDryRunDB(t *testing.T) *gorm.DB {
	t.Helper()

	db, err := gorm.Open(
		postgres.New(postgres.Config{DSN: "host=127.0.0.1 port=1 user=test dbname=test sslmode=disable"}),
		&gorm.Config{DryRun: true, DisableAutomaticPing: true},
	)
	if err != nil {
		t.Fatalf("构造 dry-run gorm 句柄失败: %v", err)
	}
	return db
}
