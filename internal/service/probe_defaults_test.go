package service

import "testing"

func TestFillProbeDefaults(t *testing.T) {
	vars := map[string]string{"READINESS_PERIOD": "9"}
	fillProbeDefaults(vars)
	if vars["READINESS_PERIOD"] != "9" {
		t.Fatalf("参数档给的值被覆盖了: %s", vars["READINESS_PERIOD"])
	}
	if vars["LIVENESS_INITIAL_DELAY"] != "300" || vars["READINESS_SUCCESS"] != "1" {
		t.Fatalf("默认值没补上: %v", vars)
	}
	if len(vars) != 10 {
		t.Fatalf("应补到 10 个键，实际 %d", len(vars))
	}
}
