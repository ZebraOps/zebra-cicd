package core

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/ZebraOps/zebra-cicd/pkg/log"
)

type JenkinsConfig struct {
	BuildWaitTimeout time.Duration
	PollInterval     time.Duration
}

type JenkinsClient struct {
	baseURL  string
	username string
	password string
	client   *http.Client
	config   JenkinsConfig

	// CSRF crumb 缓存。Jenkins 默认开启 CSRF 保护：所有 POST（createItem /
	// buildWithParameters）不带 crumb 会被直接 403，而且响应是 HTML 页面，
	// 看起来像「权限不足」，很容易误判成账号没权限。
	crumbMu        sync.Mutex
	crumbField     string
	crumbValue     string
	crumbFetchedAt time.Time
}

type JenkinsBuildResult struct {
	JobName     string
	BuildNumber int
	QueueID     int
}

type JenkinsBuildStatus struct {
	Number   int    `json:"number"`
	Result   string `json:"result"`   // SUCCESS, FAILURE, ABORTED, null (in progress)
	Building bool   `json:"building"` // true if still building
}

// NewJenkinsClient 创建新的Jenkins客户端
func NewJenkinsClient(baseURL, username, password string) *JenkinsClient {
	// 必须带 cookie jar：Jenkins 的 CSRF crumb 是绑定在会话上的，
	// 只发 crumb 头、不保留 JSESSIONID，仍然会返回
	// 「No valid crumb was included in the request」——这点很容易踩。
	jar, _ := cookiejar.New(nil)
	return &JenkinsClient{
		baseURL:  baseURL,
		username: username,
		password: password,
		client:   &http.Client{Timeout: 30 * time.Second, Jar: jar},
		config: JenkinsConfig{
			BuildWaitTimeout: 2 * time.Minute,
			PollInterval:     5 * time.Second,
		},
	}
}

// NewJenkinsClientWithConfig 创建带自定义配置的Jenkins客户端
func NewJenkinsClientWithConfig(baseURL, username, password string, config JenkinsConfig) *JenkinsClient {
	jc := NewJenkinsClient(baseURL, username, password)
	jc.config = config
	return jc
}

// crumb 取 Jenkins 的 CSRF token（缓存 10 分钟）。
// Jenkins 2.x 默认开启 CSRF：POST 不带 crumb 一律 403。
func (jc *JenkinsClient) crumb() (string, string) {
	jc.crumbMu.Lock()
	defer jc.crumbMu.Unlock()

	if jc.crumbValue != "" && time.Since(jc.crumbFetchedAt) < 10*time.Minute {
		return jc.crumbField, jc.crumbValue
	}

	req, err := http.NewRequest("GET", jc.baseURL+"/crumbIssuer/api/json", nil)
	if err != nil {
		return "", ""
	}
	req.SetBasicAuth(jc.username, jc.password)

	resp, err := jc.client.Do(req)
	if err != nil {
		log.S().Warnf("获取 Jenkins crumb 失败（继续尝试不带 crumb）: %v", err)
		return "", ""
	}
	defer resp.Body.Close()

	// 404/403 = Jenkins 关闭了 CSRF 保护或该账号无权限，此时不带 crumb 也能工作
	if resp.StatusCode != http.StatusOK {
		return "", ""
	}

	var payload struct {
		Crumb             string `json:"crumb"`
		CrumbRequestField string `json:"crumbRequestField"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&payload); err != nil {
		log.S().Warnf("解析 Jenkins crumb 失败: %v", err)
		return "", ""
	}

	jc.crumbField, jc.crumbValue, jc.crumbFetchedAt = payload.CrumbRequestField, payload.Crumb, time.Now()
	return jc.crumbField, jc.crumbValue
}

// withCrumb 给 POST 请求补上 CSRF 头。
func (jc *JenkinsClient) withCrumb(req *http.Request) {
	if field, value := jc.crumb(); field != "" && value != "" {
		req.Header.Set(field, value)
	}
}

// Authenticate 测试基本认证是否有效
func (jc *JenkinsClient) Authenticate() error {
	url := fmt.Sprintf("%s/api/json", jc.baseURL)
	req, err := http.NewRequest("GET", url, nil)
	if err != nil {
		return fmt.Errorf("failed to create request: %v", err)
	}
	req.SetBasicAuth(jc.username, jc.password)

	resp, err := jc.client.Do(req)
	if err != nil {
		return fmt.Errorf("failed to authenticate: %v", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("authentication failed with status: %d", resp.StatusCode)
	}
	log.S().Infof("Jenkins authentication successful")
	return nil
}

// CheckJobExists 检查同名的job是否存在
func (jc *JenkinsClient) CheckJobExists(jobName string) (bool, error) {
	url := fmt.Sprintf("%s/job/%s/api/json", jc.baseURL, jobName)
	req, err := http.NewRequest("GET", url, nil)
	if err != nil {
		return false, fmt.Errorf("failed to create request: %v", err)
	}
	req.SetBasicAuth(jc.username, jc.password)

	resp, err := jc.client.Do(req)
	if err != nil {
		return false, fmt.Errorf("failed to check job existence: %v", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusOK {
		return true, nil
	} else if resp.StatusCode == http.StatusNotFound {
		return false, nil
	}

	return false, fmt.Errorf("unexpected status code: %d", resp.StatusCode)
}

// UpdateJobConfig 覆盖已存在 Job 的 config.xml。
//
// 为什么必须有它：老流程只在「Job 不存在时」生成配置，于是模板改了、参数档加了新参数，
// 已存在的 Job 永远拿不到——实测改完模板重新发布，Jenkins 跑的仍是旧 pipeline
// （单引号导致 Bad substitution），查了很久才发现是 Job 配置没更新。
func (jc *JenkinsClient) UpdateJobConfig(jobName, configXML string) error {
	if jobName == "" || configXML == "" {
		return fmt.Errorf("job name / config xml cannot be empty")
	}
	url := fmt.Sprintf("%s/job/%s/config.xml", jc.baseURL, url.PathEscape(jobName))
	req, err := http.NewRequest("POST", url, strings.NewReader(configXML))
	if err != nil {
		return fmt.Errorf("failed to create request: %v", err)
	}
	req.SetBasicAuth(jc.username, jc.password)
	// 必须带 charset：不带的话 Jenkins 按 ISO-8859-1 解码，
	// 中文/箭头这类多字节字符会被判成非法 XML 字符，返回 500「Failed to process config.xml」。
	req.Header.Set("Content-Type", "application/xml; charset=utf-8")
	jc.withCrumb(req)

	resp, err := jc.client.Do(req)
	if err != nil {
		return fmt.Errorf("failed to update job config: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusNoContent {
		body, _ := io.ReadAll(resp.Body)
		return fmt.Errorf("update job config failed with status %d: %s", resp.StatusCode, string(body))
	}
	return nil
}

// CreateJob 创建一个Jenkins任务 - 增强版本
func (jc *JenkinsClient) CreateJob(jobName, configXML string) error {
	// ✅ 验证 jobName 合法性
	if jobName == "" {
		return fmt.Errorf("job name cannot be empty")
	}

	// ✅ 验证 XML 非空
	if configXML == "" {
		return fmt.Errorf("job config XML cannot be empty")
	}

	url := fmt.Sprintf("%s/createItem?name=%s", jc.baseURL, url.QueryEscape(jobName))
	req, err := http.NewRequest("POST", url, strings.NewReader(configXML))
	if err != nil {
		return fmt.Errorf("failed to create request: %v", err)
	}
	req.SetBasicAuth(jc.username, jc.password)
	// 必须带 charset：不带的话 Jenkins 按 ISO-8859-1 解码，
	// 中文/箭头这类多字节字符会被判成非法 XML 字符，返回 500「Failed to process config.xml」。
	req.Header.Set("Content-Type", "application/xml; charset=utf-8")
	jc.withCrumb(req)

	resp, err := jc.client.Do(req)
	if err != nil {
		return fmt.Errorf("failed to create job: %v", err)
	}
	defer resp.Body.Close()

	// ✅ 关键改进：捕获错误响应体
	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(resp.Body)

		log.S().Errorf(
			"Jenkins create job failed [%d]\nURL: %s\nJob: %s\nError: %s\nXML:\n%s",
			resp.StatusCode,
			url,
			jobName,
			string(body),
			configXML,
		)

		return fmt.Errorf(
			"create job failed with status %d: %s",
			resp.StatusCode,
			string(body),
		)
	}

	log.S().Infof("Jenkins job created successfully: %s", jobName)
	return nil
}

// BuildJob 触发Jenkins构建（带参数）
func (jc *JenkinsClient) BuildJob(jobName string, params map[string]string) (*JenkinsBuildResult, error) {

	// 1. 构建参数 URL
	paramStr := encodeParams(params)

	// 2. 发起构建请求
	url := fmt.Sprintf("%s/job/%s/buildWithParameters", jc.baseURL, jobName)
	req, err := http.NewRequest("POST", url, strings.NewReader(paramStr))
	if err != nil {
		return nil, fmt.Errorf("failed to create request: %v", err)
	}
	req.SetBasicAuth(jc.username, jc.password)
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	jc.withCrumb(req)

	resp, err := jc.client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("failed to trigger build: %v", err)
	}
	defer resp.Body.Close()

	// ✅ 接受更多的 2xx 状态码
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("build trigger failed with status: %d", resp.StatusCode)
	}

	// 3. 获取队列 ID
	location := resp.Header.Get("Location")
	queueID := extractQueueID(location)
	if queueID == -1 {
		return nil, fmt.Errorf("failed to extract queue id from location: %s", location)
	}

	log.S().Infof("Build queued with ID: %d", queueID)

	// 4. 等待构建编号分配
	buildNumber, err := jc.waitForBuildNumber(jobName, queueID)
	if err != nil {
		return nil, fmt.Errorf("failed to get build number: %v", err)
	}

	log.S().Infof("Build started: %s #%d", jobName, buildNumber)

	return &JenkinsBuildResult{
		JobName:     jobName,
		QueueID:     queueID,
		BuildNumber: buildNumber,
	}, nil
}

// GetBuildStatus 获取构建状态
func (jc *JenkinsClient) GetBuildStatus(jobName string, buildNumber int) (*JenkinsBuildStatus, error) {
	url := fmt.Sprintf("%s/job/%s/%d/api/json", jc.baseURL, jobName, buildNumber)
	req, err := http.NewRequest("GET", url, nil)
	if err != nil {
		return nil, fmt.Errorf("failed to create request: %v", err)
	}
	req.SetBasicAuth(jc.username, jc.password)

	resp, err := jc.client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("failed to get build status: %v", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("get build status failed with status: %d", resp.StatusCode)
	}

	var status JenkinsBuildStatus
	if err := json.NewDecoder(resp.Body).Decode(&status); err != nil {
		return nil, fmt.Errorf("failed to decode response: %v", err)
	}

	return &status, nil
}

// GetBuildConsoleLog 取某次构建的控制台输出（用于页面直接看日志，不用跳 Jenkins）。
// 只取尾部 tailKB 千字节以内的内容：构建日志动辄几十 MB，全量塞给浏览器不现实。
func (jc *JenkinsClient) GetBuildConsoleLog(jobName string, buildNumber int) (string, error) {
	u := fmt.Sprintf("%s/job/%s/%d/consoleText", jc.baseURL, jobName, buildNumber)
	req, err := http.NewRequest("GET", u, nil)
	if err != nil {
		return "", fmt.Errorf("failed to create request: %v", err)
	}
	req.SetBasicAuth(jc.username, jc.password)

	resp, err := jc.client.Do(req)
	if err != nil {
		return "", fmt.Errorf("failed to get build log: %v", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		// 404 = 构建号不存在（被清理/Jenkins 重启丢了）；401 = 凭据问题。
		// 这两种必须能区分，否则又会变成「日志看不到」但不知道为啥。
		return "", fmt.Errorf("jenkins 返回状态码 %d（job=%s, build=%d）", resp.StatusCode, jobName, buildNumber)
	}

	body, err := io.ReadAll(io.LimitReader(resp.Body, 2<<20)) // 最多 2MB
	if err != nil {
		return "", fmt.Errorf("read build log failed: %v", err)
	}
	return string(body), nil
}

// Helper methods

func (jbs *JenkinsBuildStatus) IsComplete() bool {
	return !jbs.Building
}

func (jbs *JenkinsBuildStatus) IsSuccess() bool {
	return jbs.Result == "SUCCESS"
}

func extractQueueID(location string) int {
	re := regexp.MustCompile(`/queue/item/(\d+)/?$`)
	matches := re.FindStringSubmatch(location)
	if len(matches) > 1 {
		if id, err := strconv.Atoi(matches[1]); err == nil {
			return id
		}
	}
	return -1
}

func encodeParams(params map[string]string) string {
	var parts []string
	for key, value := range params {
		parts = append(parts, fmt.Sprintf("%s=%s", url.QueryEscape(key), url.QueryEscape(value)))
	}
	return strings.Join(parts, "&")
}

func (jc *JenkinsClient) getBuildNumberFromQueue(queueID int) (int, error) {
	url := fmt.Sprintf("%s/queue/item/%d/api/json", jc.baseURL, queueID)
	req, err := http.NewRequest("GET", url, nil)
	if err != nil {
		return 0, fmt.Errorf("failed to create request: %v", err)
	}
	req.SetBasicAuth(jc.username, jc.password)

	resp, err := jc.client.Do(req)
	if err != nil {
		return 0, fmt.Errorf("failed to get queue info: %v", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return 0, fmt.Errorf("queue info check failed with status: %d", resp.StatusCode)
	}

	var queueInfo struct {
		Executable struct {
			Number int `json:"number"`
		} `json:"executable"`
		Why string `json:"why"`
	}

	if err := json.NewDecoder(resp.Body).Decode(&queueInfo); err != nil {
		return 0, fmt.Errorf("failed to decode queue info: %v", err)
	}

	if queueInfo.Executable.Number > 0 {
		return queueInfo.Executable.Number, nil
	}

	return 0, fmt.Errorf("build not assigned yet: %s", queueInfo.Why)
}

func (jc *JenkinsClient) waitForBuildNumber(jobName string, queueID int) (int, error) {
	timeout := time.After(jc.config.BuildWaitTimeout)
	ticker := time.NewTicker(jc.config.PollInterval)
	defer ticker.Stop()

	for {
		select {
		case <-timeout:
			return 0, fmt.Errorf("timeout waiting for build number assignment (limit: %v)", jc.config.BuildWaitTimeout)
		case <-ticker.C:
			buildNumber, err := jc.getBuildNumberFromQueue(queueID)
			if err == nil && buildNumber > 0 {
				return buildNumber, nil
			}
		}
	}
}
