package worker

import (
	"context"
	"errors"
	"testing"

	"github.com/ZebraOps/zebra-cicd/pkg/queue"
	"github.com/hibiken/asynq"
)

// TestHandleDeployTask_InvalidPayload payload 非法时必须打上 SkipRetry，
// 否则 asynq 会对一条永远解析失败的坏消息反复重试。
func TestHandleDeployTask_InvalidPayload(t *testing.T) {
	w := NewDeployWorker(nil) // payload 解析失败时不会用到 deploySvc

	cases := []struct {
		name    string
		payload []byte
	}{
		{"非法 JSON", []byte(`{"task_id":`)},
		{"类型不匹配", []byte(`{"task_id":"abc"}`)},
		{"空 payload", []byte(``)},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			task := asynq.NewTask(queue.TypeDeployTask, tc.payload)

			err := w.HandleDeployTask(context.Background(), task)
			if err == nil {
				t.Fatal("期望返回错误，实际为 nil")
			}
			if !errors.Is(err, asynq.SkipRetry) {
				t.Fatalf("错误 %q 未包装 asynq.SkipRetry", err.Error())
			}
		})
	}
}
