package service

import (
	"os"
	"testing"
	"time"
)

// 超时时间可配：测试/调试时不想等 3 分钟
func TestRolloutTimeout(t *testing.T) {
	os.Unsetenv("ZEBRA_DEPLOY_ROLLOUT_TIMEOUT_SECONDS")
	if got := rolloutTimeout(); got != 180*time.Second {
		t.Fatalf("默认超时 = %v, want 180s", got)
	}

	t.Setenv("ZEBRA_DEPLOY_ROLLOUT_TIMEOUT_SECONDS", "20")
	if got := rolloutTimeout(); got != 20*time.Second {
		t.Fatalf("配置后 = %v, want 20s", got)
	}

	t.Setenv("ZEBRA_DEPLOY_ROLLOUT_TIMEOUT_SECONDS", "abc")
	if got := rolloutTimeout(); got != 180*time.Second {
		t.Fatalf("非法值应回落默认, got %v", got)
	}
}

// 拉镜像失败/崩溃循环必须被认成"不会自己好"，否则要白等满超时
func TestFatalWaitingReasonsCoverCommonCases(t *testing.T) {
	for _, r := range []string{"ImagePullBackOff", "ErrImagePull", "CrashLoopBackOff", "CreateContainerConfigError"} {
		if _, ok := fatalWaitingReasons[r]; !ok {
			t.Fatalf("%s 应该被当作致命等待原因", r)
		}
	}
	// ContainerCreating / Pending 是正常过程，不能算失败
	for _, r := range []string{"ContainerCreating", "PodInitializing"} {
		if _, ok := fatalWaitingReasons[r]; ok {
			t.Fatalf("%s 不该出现在致命列表里", r)
		}
	}
}
