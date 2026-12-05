package core

import (
	"os"
	"testing"

	"github.com/ZebraOps/zebra-cicd/internal/types"
	"github.com/ZebraOps/zebra-cicd/pkg/log"
)

// TestMain 初始化全局日志。
// pkg/log 的 S() 在未初始化时返回 nil，被 core/service 的日志调用点直接解引用会 panic，
// 所以这些包的单测必须先装载 logger。级别设为 error，避免测试输出刷屏。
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
