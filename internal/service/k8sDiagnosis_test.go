package service

import "testing"

// 有问题的 Pod 必须排在前面，且健康 Pod 不会被算成问题
func TestSplitPodsByHealth(t *testing.T) {
	exit := int32(1)
	pods := []PodDetail{
		{Name: "ok-1", Ready: true},
		{Name: "bad-crash", Ready: true, Restarts: 3},
		{Name: "bad-img", Ready: false, Containers: []ContainerDetail{{Name: "app", State: "waiting", Reason: "ImagePullBackOff"}}},
		{Name: "bad-exit", Ready: true, Containers: []ContainerDetail{{Name: "app", State: "running", LastExitCode: &exit}}},
		{Name: "ok-2", Ready: true, Containers: []ContainerDetail{{Name: "app", State: "running"}}},
	}
	problem, healthy := splitPodsByHealth(pods)
	if len(problem) != 3 {
		t.Fatalf("异常 Pod 应为 3 个，实际 %d：%+v", len(problem), problem)
	}
	if len(healthy) != 2 {
		t.Fatalf("正常 Pod 应为 2 个，实际 %d", len(healthy))
	}
	names := map[string]bool{}
	for _, p := range problem {
		names[p.Name] = true
	}
	for _, want := range []string{"bad-crash", "bad-img", "bad-exit"} {
		if !names[want] {
			t.Fatalf("%s 应判为异常，实际 problem=%v", want, names)
		}
	}
}
