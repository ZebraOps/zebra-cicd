package service

import (
	"strings"
	"testing"
)

func TestCreateBatch_RejectsInvalidInput(t *testing.T) {
	svc := &DeployService{}

	if _, _, err := svc.CreateBatch(BatchRequest{}); err == nil ||
		!strings.Contains(err.Error(), "环境与至少一个应用") {
		t.Fatalf("空请求应被拒，实际: %v", err)
	}

	if _, _, err := svc.CreateBatch(BatchRequest{EnvID: 1}); err == nil ||
		!strings.Contains(err.Error(), "至少一个应用") {
		t.Fatalf("没有应用应被拒，实际: %v", err)
	}

	// 校验必须在访问数据库之前完成：svc.db 是 nil，能走到 DB 就会 panic
	if _, _, err := svc.CreateBatch(BatchRequest{EnvID: 1, ApplicationIDs: []uint{1}, OnFailure: "whatever"}); err == nil ||
		!strings.Contains(err.Error(), "stop 或 continue") {
		t.Fatalf("非法失败策略应被拒，实际: %v", err)
	}
}

func TestNewBatchID(t *testing.T) {
	seen := map[string]bool{}
	for i := 0; i < 100; i++ {
		id := newBatchID()
		if !strings.HasPrefix(id, "b") || len(id) != 17 {
			t.Fatalf("批次号格式不对: %q", id)
		}
		if seen[id] {
			t.Fatalf("批次号重复: %q", id)
		}
		seen[id] = true
	}
}

func TestStatusText(t *testing.T) {
	cases := map[string]string{
		TaskStatusFailed:    "失败",
		TaskStatusCancelled: "被取消",
		TaskStatusSuccess:   "成功",
		"UNKNOWN":           "UNKNOWN",
	}
	for in, want := range cases {
		if got := statusText(in); got != want {
			t.Fatalf("statusText(%q) = %q, want %q", in, got, want)
		}
	}
}
