package core

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"
)

// newTestJenkinsClient 起一个假 Jenkins，用最短的等待/轮询间隔，避免单测拖时间。
func newTestJenkinsClient(t *testing.T, h http.HandlerFunc, cfg JenkinsConfig) *JenkinsClient {
	t.Helper()
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	return NewJenkinsClientWithConfig(srv.URL, "zebra", "secret", cfg)
}

func TestExtractQueueID(t *testing.T) {
	cases := []struct {
		name     string
		location string
		want     int
	}{
		{"带结尾斜杠", "http://jenkins:8080/queue/item/42/", 42},
		{"不带结尾斜杠", "http://jenkins:8080/queue/item/42", 42},
		{"https + 端口", "https://jenkins.example.com:8443/queue/item/7/", 7},
		{"队列号为 0", "http://jenkins/queue/item/0/", 0},
		{"队列号后还有路径", "http://jenkins/queue/item/42/extra", -1},
		{"非数字", "http://jenkins/queue/item/abc/", -1},
		{"空字符串", "", -1},
		{"不是队列地址", "http://jenkins/job/app/1/", -1},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := extractQueueID(tc.location); got != tc.want {
				t.Fatalf("extractQueueID(%q) = %d, want %d", tc.location, got, tc.want)
			}
		})
	}
}

func TestEncodeParams(t *testing.T) {
	cases := []struct {
		name   string
		params map[string]string
		want   map[string]string
	}{
		{"空参数", map[string]string{}, map[string]string{}},
		{"单参数", map[string]string{"TARGET_BRANCH": "main"}, map[string]string{"TARGET_BRANCH": "main"}},
		{
			"多参数",
			map[string]string{"TARGET_BRANCH": "release/1.0", "Repo_URL": "https://gitlab/x.git", "Tag": "20241104"},
			map[string]string{"TARGET_BRANCH": "release/1.0", "Repo_URL": "https://gitlab/x.git", "Tag": "20241104"},
		},
		{"需要转义的值", map[string]string{"Tag": "a b&c=d"}, map[string]string{"Tag": "a b&c=d"}},
		{"空值", map[string]string{"Tag": ""}, map[string]string{"Tag": ""}},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			encoded := encodeParams(tc.params)
			parsed, err := url.ParseQuery(encoded)
			if err != nil {
				t.Fatalf("encodeParams 结果不是合法 form 编码: %q, err=%v", encoded, err)
			}
			if len(parsed) != len(tc.want) {
				t.Fatalf("参数个数 = %d, want %d (raw=%q)", len(parsed), len(tc.want), encoded)
			}
			for k, want := range tc.want {
				if got := parsed.Get(k); got != want {
					t.Errorf("参数 %q = %q, want %q", k, got, want)
				}
			}
			if strings.Contains(encoded, "&") && len(parsed) == 1 {
				t.Errorf("单参数不应出现分隔符: %q", encoded)
			}
		})
	}

	t.Run("原始转义形态", func(t *testing.T) {
		got := encodeParams(map[string]string{"k": "a b&c"})
		const want = "k=a+b%26c"
		if got != want {
			t.Fatalf("encodeParams = %q, want %q", got, want)
		}
	})
}

func TestJenkinsBuildStatusPredicates(t *testing.T) {
	cases := []struct {
		name         string
		status       JenkinsBuildStatus
		wantComplete bool
		wantSuccess  bool
	}{
		{"构建中", JenkinsBuildStatus{Building: true, Result: ""}, false, false},
		{"构建成功", JenkinsBuildStatus{Building: false, Result: "SUCCESS"}, true, true},
		{"构建失败", JenkinsBuildStatus{Building: false, Result: "FAILURE"}, true, false},
		{"已中止", JenkinsBuildStatus{Building: false, Result: "ABORTED"}, true, false},
		{"result 为 null 但已结束", JenkinsBuildStatus{Building: false, Result: ""}, true, false},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := tc.status.IsComplete(); got != tc.wantComplete {
				t.Errorf("IsComplete() = %v, want %v", got, tc.wantComplete)
			}
			if got := tc.status.IsSuccess(); got != tc.wantSuccess {
				t.Errorf("IsSuccess() = %v, want %v", got, tc.wantSuccess)
			}
		})
	}
}

func TestCreateJobValidation(t *testing.T) {
	// 不设置 http client / baseURL：校验必须在任何网络调用之前完成。
	jc := &JenkinsClient{}

	cases := []struct {
		name    string
		jobName string
		xml     string
		wantErr string
	}{
		{"任务名为空", "", "<flow/>", "job name cannot be empty"},
		{"配置为空", "app-job", "", "job config XML cannot be empty"},
		{"两者都为空", "", "", "job name cannot be empty"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := jc.CreateJob(tc.jobName, tc.xml)
			if err == nil {
				t.Fatal("期望返回错误，实际为 nil")
			}
			if err.Error() != tc.wantErr {
				t.Fatalf("错误信息 = %q, want %q", err.Error(), tc.wantErr)
			}
		})
	}
}

func TestCreateJobHTTP(t *testing.T) {
	cases := []struct {
		name       string
		jobName    string
		status     int
		body       string
		wantErr    string
		wantRawQry string
	}{
		{
			name:       "创建成功",
			jobName:    "app-job",
			status:     http.StatusOK,
			body:       "",
			wantErr:    "",
			wantRawQry: "name=app-job",
		},
		{
			name:       "任务名做 URL 转义",
			jobName:    "app job/x",
			status:     http.StatusOK,
			body:       "",
			wantErr:    "",
			wantRawQry: "name=app+job%2Fx",
		},
		{
			name:       "权限不足透传响应体",
			jobName:    "app-job",
			status:     http.StatusForbidden,
			body:       "anonymous is missing the Job/Create permission",
			wantErr:    "create job failed with status 403: anonymous is missing the Job/Create permission",
			wantRawQry: "name=app-job",
		},
		{
			name:       "服务端 500",
			jobName:    "app-job",
			status:     http.StatusInternalServerError,
			body:       "boom",
			wantErr:    "create job failed with status 500: boom",
			wantRawQry: "name=app-job",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var gotMethod, gotPath, gotRawQuery, gotContentType, gotUser, gotPass string
			var gotOK bool

			jc := newTestJenkinsClient(t, func(w http.ResponseWriter, r *http.Request) {
				// crumb 是 CreateJob 之前的额外 GET，不能污染对这个接口本身的断言
				if r.Method == http.MethodGet && r.URL.Path == "/crumbIssuer/api/json" {
					w.WriteHeader(http.StatusOK)
					fmt.Fprint(w, `{"crumb":"abc123","crumbRequestField":"Jenkins-Crumb"}`)
					return
				}
				gotMethod = r.Method
				gotPath = r.URL.Path
				gotRawQuery = r.URL.RawQuery
				gotContentType = r.Header.Get("Content-Type")
				gotUser, gotPass, gotOK = r.BasicAuth()
				w.WriteHeader(tc.status)
				fmt.Fprint(w, tc.body)
			}, JenkinsConfig{BuildWaitTimeout: time.Second, PollInterval: time.Millisecond})

			err := jc.CreateJob(tc.jobName, "<flow-definition/>")

			if tc.wantErr == "" {
				if err != nil {
					t.Fatalf("期望成功，实际错误: %v", err)
				}
			} else {
				if err == nil {
					t.Fatalf("期望错误 %q，实际为 nil", tc.wantErr)
				}
				if err.Error() != tc.wantErr {
					t.Fatalf("错误信息 = %q, want %q", err.Error(), tc.wantErr)
				}
			}

			if gotMethod != http.MethodPost {
				t.Errorf("method = %s, want POST", gotMethod)
			}
			if gotPath != "/createItem" {
				t.Errorf("path = %s, want /createItem", gotPath)
			}
			if gotRawQuery != tc.wantRawQry {
				t.Errorf("raw query = %q, want %q", gotRawQuery, tc.wantRawQry)
			}
			if gotContentType != "application/xml; charset=utf-8" {
				t.Errorf("Content-Type = %q, want application/xml; charset=utf-8", gotContentType)
			}
			if !gotOK || gotUser != "zebra" || gotPass != "secret" {
				t.Errorf("basic auth = (%q,%q,%v), want (zebra,secret,true)", gotUser, gotPass, gotOK)
			}
		})
	}
}

func TestCheckJobExists(t *testing.T) {
	cases := []struct {
		name       string
		status     int
		wantExists bool
		wantErr    string
	}{
		{"存在", http.StatusOK, true, ""},
		{"不存在", http.StatusNotFound, false, ""},
		{"权限错误", http.StatusForbidden, false, "unexpected status code: 403"},
		{"服务端错误", http.StatusInternalServerError, false, "unexpected status code: 500"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var gotPath string
			jc := newTestJenkinsClient(t, func(w http.ResponseWriter, r *http.Request) {
				gotPath = r.URL.Path
				w.WriteHeader(tc.status)
			}, JenkinsConfig{BuildWaitTimeout: time.Second, PollInterval: time.Millisecond})

			exists, err := jc.CheckJobExists("app-job")
			if exists != tc.wantExists {
				t.Errorf("exists = %v, want %v", exists, tc.wantExists)
			}
			if tc.wantErr == "" {
				if err != nil {
					t.Fatalf("期望成功，实际错误: %v", err)
				}
			} else {
				if err == nil {
					t.Fatalf("期望错误 %q，实际为 nil", tc.wantErr)
				}
				if err.Error() != tc.wantErr {
					t.Fatalf("错误信息 = %q, want %q", err.Error(), tc.wantErr)
				}
			}
			if gotPath != "/job/app-job/api/json" {
				t.Errorf("path = %q, want /job/app-job/api/json", gotPath)
			}
		})
	}
}

func TestAuthenticate(t *testing.T) {
	cases := []struct {
		name    string
		status  int
		wantErr string
	}{
		{"认证成功", http.StatusOK, ""},
		{"认证失败", http.StatusUnauthorized, "authentication failed with status: 401"},
		{"服务端错误", http.StatusInternalServerError, "authentication failed with status: 500"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var gotPath, gotUser string
			jc := newTestJenkinsClient(t, func(w http.ResponseWriter, r *http.Request) {
				gotPath = r.URL.Path
				gotUser, _, _ = r.BasicAuth()
				w.WriteHeader(tc.status)
			}, JenkinsConfig{BuildWaitTimeout: time.Second, PollInterval: time.Millisecond})

			err := jc.Authenticate()
			if tc.wantErr == "" {
				if err != nil {
					t.Fatalf("期望成功，实际错误: %v", err)
				}
			} else {
				if err == nil || err.Error() != tc.wantErr {
					t.Fatalf("错误 = %v, want %q", err, tc.wantErr)
				}
			}
			if gotPath != "/api/json" {
				t.Errorf("path = %q, want /api/json", gotPath)
			}
			if gotUser != "zebra" {
				t.Errorf("认证用户 = %q, want zebra", gotUser)
			}
		})
	}
}

func TestBuildJob(t *testing.T) {
	t.Run("触发成功并等待到构建号", func(t *testing.T) {
		var gotForm url.Values
		var gotContentType string
		var queueAsked bool

		jc := newTestJenkinsClient(t, func(w http.ResponseWriter, r *http.Request) {
			switch {
			case r.Method == http.MethodGet && r.URL.Path == "/crumbIssuer/api/json":
				// CSRF crumb：Jenkins 默认开启，POST 不带它会 403
				w.WriteHeader(http.StatusOK)
				fmt.Fprint(w, `{"crumb":"abc123","crumbRequestField":"Jenkins-Crumb"}`)
			case r.Method == http.MethodPost && r.URL.Path == "/job/app-job/buildWithParameters":
				if got := r.Header.Get("Jenkins-Crumb"); got != "abc123" {
					t.Errorf("buildWithParameters 未带 CSRF crumb，实际 %q", got)
				}
				gotContentType = r.Header.Get("Content-Type")
				_ = r.ParseForm()
				gotForm = r.PostForm
				w.Header().Set("Location", "http://"+r.Host+"/queue/item/17/")
				w.WriteHeader(http.StatusCreated)
			case r.Method == http.MethodGet && r.URL.Path == "/queue/item/17/api/json":
				queueAsked = true
				w.WriteHeader(http.StatusOK)
				fmt.Fprint(w, `{"executable":{"number":9},"why":null}`)
			default:
				t.Errorf("未预期的请求: %s %s", r.Method, r.URL.Path)
				w.WriteHeader(http.StatusNotFound)
			}
		}, JenkinsConfig{BuildWaitTimeout: 2 * time.Second, PollInterval: time.Millisecond})

		result, err := jc.BuildJob("app-job", map[string]string{
			"TARGET_BRANCH": "main",
			"Tag":           "20241104120000",
		})
		if err != nil {
			t.Fatalf("期望成功，实际错误: %v", err)
		}
		if result.JobName != "app-job" || result.QueueID != 17 || result.BuildNumber != 9 {
			t.Fatalf("结果 = %+v, want {app-job 9 17}", *result)
		}
		if !queueAsked {
			t.Error("未轮询队列接口获取构建号")
		}
		if gotContentType != "application/x-www-form-urlencoded" {
			t.Errorf("Content-Type = %q", gotContentType)
		}
		if gotForm.Get("TARGET_BRANCH") != "main" || gotForm.Get("Tag") != "20241104120000" {
			t.Errorf("构建参数 = %v", gotForm)
		}
	})

	t.Run("触发返回 5xx", func(t *testing.T) {
		jc := newTestJenkinsClient(t, func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusInternalServerError)
		}, JenkinsConfig{BuildWaitTimeout: time.Second, PollInterval: time.Millisecond})

		_, err := jc.BuildJob("app-job", nil)
		const want = "build trigger failed with status: 500"
		if err == nil || err.Error() != want {
			t.Fatalf("错误 = %v, want %q", err, want)
		}
	})

	t.Run("缺少 Location 头", func(t *testing.T) {
		jc := newTestJenkinsClient(t, func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusCreated)
		}, JenkinsConfig{BuildWaitTimeout: time.Second, PollInterval: time.Millisecond})

		_, err := jc.BuildJob("app-job", nil)
		const want = "failed to extract queue id from location: "
		if err == nil || err.Error() != want {
			t.Fatalf("错误 = %v, want %q", err, want)
		}
	})

	t.Run("队列一直未分配构建号", func(t *testing.T) {
		jc := newTestJenkinsClient(t, func(w http.ResponseWriter, r *http.Request) {
			switch r.Method {
			case http.MethodPost:
				w.Header().Set("Location", "http://"+r.Host+"/queue/item/5/")
				w.WriteHeader(http.StatusCreated)
			case http.MethodGet:
				w.WriteHeader(http.StatusOK)
				fmt.Fprint(w, `{"executable":{"number":0},"why":"waiting for next available executor"}`)
			}
		}, JenkinsConfig{BuildWaitTimeout: 60 * time.Millisecond, PollInterval: 10 * time.Millisecond})

		_, err := jc.BuildJob("app-job", nil)
		const want = "failed to get build number: timeout waiting for build number assignment (limit: 60ms)"
		if err == nil || err.Error() != want {
			t.Fatalf("错误 = %v, want %q", err, want)
		}
	})
}

func TestGetBuildStatus(t *testing.T) {
	cases := []struct {
		name       string
		status     int
		body       string
		wantStatus *JenkinsBuildStatus
		wantErr    string
		wantPrefix bool
	}{
		{
			name:       "成功",
			status:     http.StatusOK,
			body:       `{"number":3,"result":"SUCCESS","building":false}`,
			wantStatus: &JenkinsBuildStatus{Number: 3, Result: "SUCCESS", Building: false},
		},
		{
			name:       "构建中",
			status:     http.StatusOK,
			body:       `{"number":4,"result":null,"building":true}`,
			wantStatus: &JenkinsBuildStatus{Number: 4, Result: "", Building: true},
		},
		{
			name:    "404",
			status:  http.StatusNotFound,
			body:    `{}`,
			wantErr: "get build status failed with status: 404",
		},
		{
			name:       "响应不是合法 JSON",
			status:     http.StatusOK,
			body:       `not-json`,
			wantErr:    "failed to decode response: ",
			wantPrefix: true,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var gotPath string
			jc := newTestJenkinsClient(t, func(w http.ResponseWriter, r *http.Request) {
				gotPath = r.URL.Path
				w.WriteHeader(tc.status)
				fmt.Fprint(w, tc.body)
			}, JenkinsConfig{BuildWaitTimeout: time.Second, PollInterval: time.Millisecond})

			got, err := jc.GetBuildStatus("app-job", 3)

			if tc.wantErr != "" {
				if err == nil {
					t.Fatalf("期望错误 %q，实际为 nil", tc.wantErr)
				}
				if tc.wantPrefix {
					if !strings.HasPrefix(err.Error(), tc.wantErr) {
						t.Fatalf("错误 = %q, want 前缀 %q", err.Error(), tc.wantErr)
					}
				} else if err.Error() != tc.wantErr {
					t.Fatalf("错误 = %q, want %q", err.Error(), tc.wantErr)
				}
			} else if err != nil {
				t.Fatalf("期望成功，实际错误: %v", err)
			}

			if tc.wantStatus != nil {
				if got == nil {
					t.Fatal("状态为 nil")
				}
				if *got != *tc.wantStatus {
					t.Fatalf("状态 = %+v, want %+v", *got, *tc.wantStatus)
				}
			}
			if gotPath != "/job/app-job/3/api/json" {
				t.Errorf("path = %q, want /job/app-job/3/api/json", gotPath)
			}
		})
	}
}

// 保证 JenkinsBuildStatus 的 JSON 契约与 Jenkins API 字段一致（result/building/number）。
func TestJenkinsBuildStatusJSONContract(t *testing.T) {
	raw := []byte(`{"number":11,"result":"FAILURE","building":false}`)
	var st JenkinsBuildStatus
	if err := json.Unmarshal(raw, &st); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if st.Number != 11 || st.Result != "FAILURE" || st.Building {
		t.Fatalf("解析结果 = %+v", st)
	}
}
