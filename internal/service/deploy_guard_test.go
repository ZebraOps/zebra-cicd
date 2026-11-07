package service

import (
	"strings"
	"testing"
)

// 互斥提示要带上"被哪条任务挡着"，否则用户只会看到「发布失败」。
func TestTaskInFlightError_Message(t *testing.T) {
	err := &TaskInFlightError{TaskID: 42, Status: TaskStatusDeploying}
	msg := err.Error()
	if !strings.Contains(msg, "#42") || !strings.Contains(msg, TaskStatusDeploying) {
		t.Fatalf("message = %q, 期望包含任务号与状态", msg)
	}
}

// 预览必须拒绝缺参数的请求，而不是拿 0 去查库
func TestPreviewDeployment_RequiresAppAndEnv(t *testing.T) {
	svc := &DeployService{db: newDryRunDB(t)}
	if _, err := svc.PreviewDeployment(PreviewRequest{}); err == nil {
		t.Fatal("期望报错，实际为 nil")
	}
}
