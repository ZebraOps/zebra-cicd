package service

import (
	"testing"

	"github.com/ZebraOps/zebra-cicd/internal/handler"
)

func newCopyService(t *testing.T) *ApplicationService {
	t.Helper()
	db := newDryRunDB(t)
	return &ApplicationService{
		db:         db,
		deployRepo: handler.NewApplicationDeploymentRepository(db),
	}
}

// 复制部署配置必须至少给一个目标环境：否则调用方以为复制成功了，
// 实际什么都没发生。
func TestCopyApplicationDeployment_RequiresTargets(t *testing.T) {
	svc := newCopyService(t)
	_, _, err := svc.CopyApplicationDeployment(1, nil, "tester")
	if err == nil || err.Error() != "请至少选择一个目标环境" {
		t.Fatalf("err = %v, want 请至少选择一个目标环境", err)
	}
}

// 目标环境里出现 0（前端没选）要跳过，而不是崩掉或建一条脏数据。
func TestCopyApplicationDeployment_SkipsInvalidEnvironment(t *testing.T) {
	svc := newCopyService(t)
	created, skipped, err := svc.CopyApplicationDeployment(1, []uint{0}, "tester")
	if err != nil {
		t.Fatalf("err = %v, want nil", err)
	}
	if created != 0 {
		t.Fatalf("created = %d, want 0", created)
	}
	if len(skipped) != 1 || skipped[0] != 0 {
		t.Fatalf("skipped = %v, want [0]", skipped)
	}
}
