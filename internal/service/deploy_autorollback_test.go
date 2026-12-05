package service

import (
	"testing"

	"github.com/ZebraOps/zebra-cicd/internal/model"
)

// 默认关闭：配置文件里不开就不回滚（用户自己决定用不用）
func TestShouldAutoRollback_DefaultOff(t *testing.T) {
	cfg := &model.ApplicationDeployment{}
	if shouldAutoRollback(&model.DeployTask{}, cfg) {
		t.Fatal("默认应该是关闭的")
	}
}

func TestShouldAutoRollback_Enabled(t *testing.T) {
	cfg := &model.ApplicationDeployment{
		ApplicationDeploymentRequest: model.ApplicationDeploymentRequest{AutoRollbackOnFailure: true},
	}
	if !shouldAutoRollback(&model.DeployTask{ID: 10}, cfg) {
		t.Fatal("打开开关后应该回滚")
	}
}

// 回滚任务自己失败时不能再回滚，否则会套娃
func TestShouldAutoRollback_SkipsRollbackTasks(t *testing.T) {
	cfg := &model.ApplicationDeployment{
		ApplicationDeploymentRequest: model.ApplicationDeploymentRequest{AutoRollbackOnFailure: true},
	}
	task := &model.DeployTask{ID: 11, RollbackFrom: 9}
	if shouldAutoRollback(task, cfg) {
		t.Fatal("回滚任务失败不应再触发回滚")
	}
}

// 没有部署配置（老数据）时不能回滚
func TestShouldAutoRollback_NilConfig(t *testing.T) {
	if shouldAutoRollback(&model.DeployTask{ID: 1}, nil) {
		t.Fatal("没有配置时应该跳过")
	}
}
