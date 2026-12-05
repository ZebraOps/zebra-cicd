package service

import (
	"testing"

	"github.com/ZebraOps/zebra-cicd/internal/model"
)

// 回滚只允许回到成功的版本：失败任务没有可用镜像，放过去会让用户以为回滚了。
func TestRollbackTask_RejectsNonSuccessSource(t *testing.T) {
	svc := &DeployService{db: newDryRunDB(t)}

	if _, err := svc.RollbackTask(1, "tester"); err == nil {
		t.Fatal("期望报错，实际为 nil")
	}
}

// 回滚沿用源任务的 image tag；正常发布才生成新时间戳。
func TestResolveImageTag(t *testing.T) {
	rollback := &model.DeployTask{ImageTag: "20261106144644", SkipBuild: true}
	resolveImageTag(rollback)
	if rollback.ImageTag != "20261106144644" {
		t.Fatalf("回滚 tag = %q, 期望沿用源任务", rollback.ImageTag)
	}

	normal := &model.DeployTask{}
	resolveImageTag(normal)
	if len(normal.ImageTag) != 14 {
		t.Fatalf("正常发布 tag = %q, 期望 14 位时间戳", normal.ImageTag)
	}
}
