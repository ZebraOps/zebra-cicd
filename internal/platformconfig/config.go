// Package platformconfig 读平台配置中心（/internal/settings/effective），30 秒 TTL。
//
// 为什么不做成完整配置框架：CICD 只有两个值要热改（批量上限、僵死任务阈值），
// 为一个两位数的取值引入 schema 注册、监听、版本协商是过度设计。
// 请求到来时按 TTL 判断要不要拉一次，没有请求就不花资源。
package platformconfig

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"sync"
	"time"
)

const defaultURL = "http://127.0.0.1:4125/internal/settings/effective"

var (
	mu        sync.Mutex
	cache     = map[string]string{}
	fetchedAt time.Time
	lastErr   string
	ttl       = 30 * time.Second
)

func init() {
	if v := os.Getenv("ZEBRA_CONFIG_TTL_SECONDS"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 {
			ttl = time.Duration(n) * time.Second
		}
	}
}

// Invalidate 丢掉缓存，下次读取重新拉一遍。
//
// 「测试通知」这类由用户当场触发的动作必须用它：刚保存的 webhook/secret 若还在
// 30 秒缓存窗口里，测试会用旧值发出去——表现为「刚填好密钥，测试还是失败」，
// 而真实原因是代码根本没看到新值。
func Invalidate() {
	mu.Lock()
	cache = map[string]string{}
	fetchedAt = time.Time{}
	mu.Unlock()
}

func refreshLocked() {
	token := os.Getenv("ZEBRA_INTERNAL_TOKEN")
	if token == "" {
		lastErr = "未配置 ZEBRA_INTERNAL_TOKEN，用代码默认值"
		fetchedAt = time.Now()
		return
	}
	base := os.Getenv("ZEBRA_SETTINGS_URL")
	if base == "" {
		base = defaultURL
	}
	u, err := url.Parse(base)
	if err != nil {
		lastErr = err.Error()
		fetchedAt = time.Now()
		return
	}
	q := u.Query()
	q.Set("service", "cicd")
	u.RawQuery = q.Encode()

	client := &http.Client{Timeout: 3 * time.Second}
	req, err := http.NewRequest(http.MethodGet, u.String(), nil)
	if err != nil {
		lastErr = err.Error()
		fetchedAt = time.Now()
		return
	}
	req.Header.Set("X-Internal-Token", token)
	resp, err := client.Do(req)
	if err != nil {
		lastErr = err.Error()
		fetchedAt = time.Now()
		return
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		lastErr = fmt.Sprintf("HTTP %d", resp.StatusCode)
		fetchedAt = time.Now()
		return
	}
	var payload struct {
		Values map[string]string `json:"values"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&payload); err != nil {
		lastErr = err.Error()
		fetchedAt = time.Now()
		return
	}
	cache, lastErr = payload.Values, ""
	fetchedAt = time.Now()
}

// Key 是该服务会读取的配置项清单。
// check-settings-keys.py 用它做「库里有行、没人读」和「读了、库里没行」的双向校验。
var Key = struct {
	MaxBatchSize      string
	StaleTimeoutMin   string
	AutoRollbackDeflt string
}{
	MaxBatchSize:      "cicd.deploy.max_batch_size",
	StaleTimeoutMin:   "cicd.task.stale_timeout_minutes",
	AutoRollbackDeflt: "feature.deploy.auto_rollback_default",
}

func raw(key string) (string, bool) {
	mu.Lock()
	defer mu.Unlock()
	if time.Since(fetchedAt) > ttl {
		refreshLocked()
	}
	v, ok := cache[key]
	return v, ok && v != ""
}

// Int 取整数配置；拉不到、没配、类型不对都回落默认值。
func Int(key string, def int) int {
	v, ok := raw(key)
	if !ok {
		return def
	}
	n, err := strconv.Atoi(v)
	if err != nil {
		return def
	}
	return n
}

// Bool 取布尔配置；只认 1/true/yes/on，其余按 false，读不到回落 def。
// String 取文本配置；拉不到或没配就回落默认值。
func String(key, def string) string {
	if v, ok := raw(key); ok {
		return v
	}
	return def
}

func Bool(key string, def bool) bool {
	v, ok := raw(key)
	if !ok {
		return def
	}
	switch v {
	case "1", "true", "TRUE", "True", "yes", "on":
		return true
	case "0", "false", "FALSE", "False", "no", "off":
		return false
	}
	return def
}

// Status 给 /health 用：能看出到底用的是平台配置还是默认值。
func Status() map[string]any {
	mu.Lock()
	defer mu.Unlock()
	return map[string]any{
		"cached_keys": len(cache),
		"last_error":  lastErr,
		"fetched_at":  fetchedAt.Unix(),
	}
}
