package service

import (
	"strings"
	"testing"
)

func TestParseExpectedStatus(t *testing.T) {
	cases := []struct {
		spec, label string
		code        int
		want, bad   bool
	}{
		{"", "默认 2xx", 200, true, false},
		{"", "默认 2xx", 204, true, false},
		{"", "默认不含 5xx", 503, false, false},
		{"200", "单码", 200, true, false},
		{"200", "单码不含其它", 201, false, false},
		{"200,204", "逗号列表", 204, true, false},
		{"500-599", "区间", 503, true, false},
		{"200-299", "区间上界", 200, true, false},
		{"200,300-399", "混合", 302, true, false},
		{"200-abc", "非法区间", 0, false, true},
		{"99", "越界码", 0, false, true},
	}

	for _, c := range cases {
		matcher, _, err := parseExpectedStatus(c.spec)
		if c.bad {
			if err == nil {
				t.Fatalf("%s: spec=%q 应该报错", c.label, c.spec)
			}
			continue
		}
		if err != nil {
			t.Fatalf("%s: spec=%q 不该报错: %v", c.label, c.spec, err)
		}
		if got := matcher(c.code); got != c.want {
			t.Fatalf("%s: spec=%q code=%d got=%v want=%v", c.label, c.spec, c.code, got, c.want)
		}
	}
}

func TestParseHealthHeaders(t *testing.T) {
	lines := []string{
		"Authorization: token-value",
		"X-Trace-Id=xyz",
		"",
		"# 注释行要忽略",
		"Host: example",
	}
	got := parseHealthHeaders(strings.Join(lines, "\n"))
	want := map[string]string{
		"Authorization": "token-value",
		"X-Trace-Id":    "xyz",
		"Host":          "example",
	}
	if len(got) != len(want) {
		t.Fatalf("头数量 = %d, want %d (%v)", len(got), len(want), got)
	}
	for k, v := range want {
		if got[k] != v {
			t.Fatalf("%s = %q, want %q", k, got[k], v)
		}
	}
}

func TestParseHealthHeaders_IgnoresGarbage(t *testing.T) {
	raw := strings.Join([]string{"没有分隔符", ":", "  "}, "\n")
	if got := parseHealthHeaders(raw); len(got) != 0 {
		t.Fatalf("应该全部忽略，实际 %v", got)
	}
}
