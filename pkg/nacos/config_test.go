package nacos

import (
	"strings"
	"testing"

	"go.uber.org/zap"
)

func TestParseServerAddr(t *testing.T) {
	cases := []struct {
		name     string
		in       string
		wantHost string
		wantPort uint64
		wantErr  string
	}{
		{"host:port", "192.168.192.87:8848", "192.168.192.87", 8848, ""},
		{"域名:port", "nacos.example.com:8849", "nacos.example.com", 8849, ""},
		{"前后空白会被裁剪", "  10.0.0.5:8848  ", "10.0.0.5", 8848, ""},
		{"缺端口用默认 8848", "nacos.example.com", "nacos.example.com", 8848, ""},
		{"IPv6 带端口", "[::1]:8848", "::1", 8848, ""},
		{"空字符串", "", "", 0, "nacos server address is empty"},
		{"纯空白", "   ", "", 0, "nacos server address is empty"},
		{"端口不是数字", "127.0.0.1:abc", "", 0, `parse nacos port "abc"`},
		{"带 scheme 会被拒绝", "http://nacos:8848", "", 0, `parse nacos server address "http://nacos:8848"`},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			host, port, err := parseServerAddr(tc.in)

			if tc.wantErr != "" {
				if err == nil {
					t.Fatalf("期望错误 %q，实际为 nil", tc.wantErr)
				}
				if !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("错误 = %q, 期望包含 %q", err.Error(), tc.wantErr)
				}
				return
			}

			if err != nil {
				t.Fatalf("期望成功，实际错误: %v", err)
			}
			if host != tc.wantHost || port != tc.wantPort {
				t.Fatalf("= (%q,%d), want (%q,%d)", host, port, tc.wantHost, tc.wantPort)
			}
		})
	}
}

// TestConfigPrecedence 覆盖"Nacos 配置优先、缺省回落默认值"的覆盖优先级。
func TestConfigPrecedence(t *testing.T) {
	cfg := &CICDConfig{}
	cfg.Database.URL = "postgres://nacos/db"
	cfg.GitLab.Token = "nacos-token"
	cfg.GitLab.URL = "https://gitlab.nacos"
	cfg.Jenkins.URL = "https://jenkins.nacos"
	cfg.Jenkins.Password = "nacos-pass"
	cfg.Harbor.URL = "https://harbor.nacos"
	cfg.Redis.Addr = "redis.nacos:6379"
	cfg.Redis.Password = "redis-pass"

	loaders := []struct {
		name   string
		call   func(l *CICDConfigLoader, def string) string
		want   string
		defVal string
	}{
		{"database_url", func(l *CICDConfigLoader, d string) string { return l.LoadDatabaseURL(d) }, "postgres://nacos/db", "postgres://default/db"},
		{"gitlab_token", func(l *CICDConfigLoader, d string) string { return l.LoadGitLabToken(d) }, "nacos-token", "default-token"},
		{"gitlab_url", func(l *CICDConfigLoader, d string) string { return l.LoadGitLabURL(d) }, "https://gitlab.nacos", "https://gitlab.default"},
		{"jenkins_url", func(l *CICDConfigLoader, d string) string { return l.LoadJenkinsURL(d) }, "https://jenkins.nacos", "https://jenkins.default"},
		{"jenkins_password", func(l *CICDConfigLoader, d string) string { return l.LoadJenkinsPassword(d) }, "nacos-pass", "default-pass"},
		{"harbor_url", func(l *CICDConfigLoader, d string) string { return l.LoadHarborURL(d) }, "https://harbor.nacos", "https://harbor.default"},
		{"redis_addr", func(l *CICDConfigLoader, d string) string { return l.LoadRedisAddr(d) }, "redis.nacos:6379", "127.0.0.1:6379"},
		{"redis_password", func(l *CICDConfigLoader, d string) string { return l.LoadRedisPassword(d) }, "redis-pass", "default-redis-pass"},
	}

	withConfig := &CICDConfigLoader{logger: zap.NewNop(), config: cfg}
	withoutConfig := &CICDConfigLoader{logger: zap.NewNop()}

	for _, l := range loaders {
		t.Run(l.name+" 有 Nacos 配置时优先", func(t *testing.T) {
			if got := l.call(withConfig, l.defVal); got != l.want {
				t.Fatalf("%s = %q, want %q", l.name, got, l.want)
			}
		})
		t.Run(l.name+" 无 Nacos 配置时回落默认值", func(t *testing.T) {
			if got := l.call(withoutConfig, l.defVal); got != l.defVal {
				t.Fatalf("%s = %q, want 默认值 %q", l.name, got, l.defVal)
			}
		})
	}
}

func TestConfigPrecedence_EmptyFieldFallsBack(t *testing.T) {
	// Nacos 里字段为空字符串时应回落默认值，而不是用空值覆盖
	empty := &CICDConfigLoader{logger: zap.NewNop(), config: &CICDConfig{}}

	if got := empty.LoadDatabaseURL("postgres://default"); got != "postgres://default" {
		t.Fatalf("LoadDatabaseURL = %q, want 默认值", got)
	}
	if got := empty.LoadGitLabToken("tok"); got != "tok" {
		t.Fatalf("LoadGitLabToken = %q, want 默认值", got)
	}
	if got := empty.LoadGitLabURL("https://gitlab.default"); got != "https://gitlab.default" {
		t.Fatalf("LoadGitLabURL = %q, want 默认值", got)
	}
	if got := empty.LoadJenkinsURL("https://jenkins.default"); got != "https://jenkins.default" {
		t.Fatalf("LoadJenkinsURL = %q, want 默认值", got)
	}
	// C8：Redis 密码与其余 Load* 语义一致，空字段必须回落默认值
	if got := empty.LoadRedisAddr("127.0.0.1:6379"); got != "127.0.0.1:6379" {
		t.Fatalf("LoadRedisAddr = %q, want 默认值", got)
	}
	if got := empty.LoadRedisPassword("default-redis-pass"); got != "default-redis-pass" {
		t.Fatalf("LoadRedisPassword = %q, want 默认值 default-redis-pass", got)
	}
	if got := empty.LoadJenkinsPassword("default-pass"); got != "default-pass" {
		t.Fatalf("LoadJenkinsPassword = %q, want 默认值", got)
	}
}

// TestLoadRedisPassword 覆盖 C8 的三种情形：有配置用配置、配置为空用默认、无配置用默认。
func TestLoadRedisPassword(t *testing.T) {
	withPass := &CICDConfig{}
	withPass.Redis.Password = "redis-pass"

	cases := []struct {
		name string
		cfg  *CICDConfig
		def  string
		want string
	}{
		{name: "Nacos 配置了密码", cfg: withPass, def: "default-pass", want: "redis-pass"},
		{name: "Nacos 密码为空串", cfg: &CICDConfig{}, def: "default-pass", want: "default-pass"},
		{name: "未加载到 Nacos 配置", cfg: nil, def: "default-pass", want: "default-pass"},
		{name: "默认值本身为空（无密码 Redis）", cfg: &CICDConfig{}, def: "", want: ""},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			l := &CICDConfigLoader{logger: zap.NewNop(), config: tc.cfg}
			if got := l.LoadRedisPassword(tc.def); got != tc.want {
				t.Fatalf("LoadRedisPassword = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestLoadAllConfigs(t *testing.T) {
	cfg := &CICDConfig{}
	cfg.Database.URL = "postgres://nacos/db"
	cfg.Jenkins.URL = "https://jenkins.nacos"
	loader := &CICDConfigLoader{logger: zap.NewNop(), config: cfg}

	in := map[string]string{
		"database_url":     "postgres://default/db",
		"jenkins_url":      "https://jenkins.default",
		"gitlab_url":       "https://gitlab.default",
		"redis_addr":       "127.0.0.1:6379",
		"jenkins_password": "",
		"gitlab_token":     "",
		"harbor_url":       "",
	}
	loader.LoadAllConfigs(in)

	if in["database_url"] != "postgres://nacos/db" {
		t.Errorf("database_url = %q, 应被 Nacos 覆盖", in["database_url"])
	}
	if in["jenkins_url"] != "https://jenkins.nacos" {
		t.Errorf("jenkins_url = %q, 应被 Nacos 覆盖", in["jenkins_url"])
	}
	if in["gitlab_url"] != "https://gitlab.default" {
		t.Errorf("gitlab_url = %q, 应保持默认值", in["gitlab_url"])
	}
	if in["redis_addr"] != "127.0.0.1:6379" {
		t.Errorf("redis_addr = %q, 应保持默认值", in["redis_addr"])
	}
}
