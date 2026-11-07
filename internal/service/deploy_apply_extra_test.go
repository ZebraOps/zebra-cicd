package service

import "testing"

func TestGVRForKind(t *testing.T) {
	cases := []struct {
		kind, group, version, resource string
		ok                             bool
	}{
		{"StatefulSet", "apps", "v1", "statefulsets", true},
		{"CronJob", "batch", "v1", "cronjobs", true},
		{"Ingress", "networking.k8s.io", "v1", "ingresses", true},
		{"HorizontalPodAutoscaler", "autoscaling", "v2", "horizontalpodautoscalers", true},
		{"Secret", "", "v1", "secrets", true},
		{"statefulset", "apps", "v1", "statefulsets", true}, // 大小写不敏感
		{"FooBar", "", "", "", false},
	}
	for _, c := range cases {
		gvr, ok := gvrForKind(c.kind)
		if ok != c.ok {
			t.Fatalf("%s: ok=%v, want %v", c.kind, ok, c.ok)
		}
		if !ok {
			continue
		}
		if gvr.Group != c.group || gvr.Version != c.version || gvr.Resource != c.resource {
			t.Fatalf("%s: got %v, want %s/%s %s", c.kind, gvr, c.group, c.version, c.resource)
		}
	}
}

func TestConfigMapDiff(t *testing.T) {
	before := map[string]string{"a": "1", "b": "2", "c": "3"}
	after := map[string]string{"a": "1", "b": "9", "d": "4"}

	if got := configMapDiff(nil, after); got != "新建，3 个 key" {
		t.Fatalf("新建: %q", got)
	}
	if got := configMapDiff(before, before); got != "内容无变化" {
		t.Fatalf("无变化: %q", got)
	}
	got := configMapDiff(before, after)
	want := "新增 d；修改 b；删除 c"
	if got != want {
		t.Fatalf("diff = %q, want %q", got, want)
	}
}

func TestNsOrDefault(t *testing.T) {
	if got := nsOrDefault("explicit", nil); got != "explicit" {
		t.Fatalf("显式命名空间: %q", got)
	}
	if got := nsOrDefault("", nil); got != "default" {
		t.Fatalf("task 为 nil: %q", got)
	}
}
