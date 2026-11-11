package service

import "testing"

func TestVersionLess(t *testing.T) {
	cases := []struct {
		a, b string
		want bool
	}{
		{"v1.9.0", "v1.10.0", true},   // 数字段按数值比
		{"v1.10.0", "v1.9.0", false},
		{"v2.0.0-rc1", "v2.0.0", true},
		{"v1.0.0", "v1.0.1", true},
		{"release-20261111", "release-20261112", true},
		{"v1.0.0", "v1.0.0", false},
	}
	for _, c := range cases {
		if got := versionLess(c.a, c.b); got != c.want {
			t.Fatalf("versionLess(%q,%q)=%v want %v", c.a, c.b, got, c.want)
		}
	}
}

func TestNormalizeBuildSource(t *testing.T) {
	cases := map[string]string{
		"":         "tag",
		"tag":      "tag",
		"Branch":   "branch",
		" release": "release",
		"relase":   "tag", // 拼错不再被当成 branch 静默放过
	}
	for in, want := range cases {
		if got := NormalizeBuildSource(in); got != want {
			t.Fatalf("NormalizeBuildSource(%q)=%q want %q", in, got, want)
		}
	}
}

func TestValidateBuildSource(t *testing.T) {
	if err := ValidateBuildSource("release", ""); err == nil {
		t.Fatal("release 没有前缀应该报错")
	}
	if err := ValidateBuildSource("release", "v1."); err != nil {
		t.Fatalf("release + 前缀不该报错: %v", err)
	}
	if err := ValidateBuildSource("nonsense", ""); err == nil {
		t.Fatal("非法取值应该报错")
	}
}
