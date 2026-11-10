package service

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"
)

// AuthzService 向 RBAC 要「这个 token 有哪些功能权限」，用于高危动作的**事前**拦截。
//
// 为什么不让网关统一拦：终端/上传下载/批量命令的路径里带 Pod 名、容器 ID，
// 而且 WebSocket 与 window.open 带不了 Authorization 头（token 在 query 里），
// 网关的 method+path 匹配覆盖不到这些入口，只能由业务侧按「具体 URI」判定。
type AuthzService struct {
	baseURL string
	client  *http.Client

	mu    sync.RWMutex
	cache map[string]cachedPerms
}

type cachedPerms struct {
	all   bool
	funcs []rbacFunction
	exp   time.Time
}

type rbacFunction struct {
	Method string `json:"method"`
	URI    string `json:"uri"`
}

// NewAuthzService 传 RBAC 的基础地址，例如 http://host.docker.internal:4122
func NewAuthzService(baseURL string) *AuthzService {
	return &AuthzService{
		baseURL: strings.TrimSuffix(baseURL, "/"),
		client:  &http.Client{Timeout: 5 * time.Second},
		cache:   map[string]cachedPerms{},
	}
}

// Check 判断 token 是否被允许访问 method + path。
// RBAC 不可达时返回 error，调用方按「拒绝」处理（高危动作 fail-closed）。
func (s *AuthzService) Check(token, method, path string) (bool, error) {
	if s == nil {
		return true, nil // 没装授权服务时不做拦截，保持向后兼容
	}
	if token == "" {
		return false, fmt.Errorf("缺少访问令牌")
	}
	p, err := s.perms(token)
	if err != nil {
		return false, err
	}
	if p.all {
		return true, nil
	}
	for _, f := range p.funcs {
		if f.Method != "" && f.Method != "*" && !strings.EqualFold(f.Method, method) {
			continue
		}
		// RBAC 里存的是「网关路径」（/cicd/api/...），而 CICD 内部拿到的是服务本地路径
		// （/api/...）。两种形式都要认，否则功能点只能满足其中一边。
		if matchURI(f.URI, path) || matchURI(f.URI, "/cicd"+path) || matchURI(strings.TrimPrefix(f.URI, "/cicd"), path) {
			return true, nil
		}
	}
	return false, nil
}

// matchURI 支持：精确、后缀 * 前缀通配、中间 * 通配（/a/*/b 匹配 /a/x/b）、{param} 占位
func matchURI(pattern, path string) bool {
	if pattern == "" {
		return false
	}
	if pattern == path {
		return true
	}
	if strings.Contains(pattern, "{") || strings.Contains(pattern, "*") {
		pat := strings.Split(pattern, "/")
		segs := strings.Split(path, "/")
		if len(pat) != len(segs) {
			// 后缀 * 允许匹配剩余任意层
			if strings.HasSuffix(pattern, "*") {
				prefix := strings.TrimSuffix(pattern, "*")
				return strings.HasPrefix(path, prefix)
			}
			return false
		}
		for i := range pat {
			if pat[i] == "*" || (strings.HasPrefix(pat[i], "{") && strings.HasSuffix(pat[i], "}")) {
				continue
			}
			if pat[i] != segs[i] {
				return false
			}
		}
		return true
	}
	return false
}

func (s *AuthzService) perms(token string) (*cachedPerms, error) {
	s.mu.RLock()
	if c, ok := s.cache[token]; ok && time.Now().Before(c.exp) {
		s.mu.RUnlock()
		cp := c
		return &cp, nil
	}
	s.mu.RUnlock()

	req, err := http.NewRequest(http.MethodGet, s.baseURL+"/api/authorization", nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := s.client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("RBAC 不可达: %w", err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("RBAC 返回 HTTP %d", resp.StatusCode)
	}
	var out struct {
		Code int `json:"code"`
		Data struct {
			Permissions struct {
				All       bool           `json:"all"`
				Functions []rbacFunction `json:"functions"`
			} `json:"permissions"`
		} `json:"data"`
	}
	if err := json.Unmarshal(body, &out); err != nil {
		return nil, fmt.Errorf("解析 RBAC 响应失败: %w", err)
	}
	c := cachedPerms{
		all:   out.Data.Permissions.All,
		funcs: out.Data.Permissions.Functions,
		exp:   time.Now().Add(60 * time.Second), // 权限变更 1 分钟内生效
	}
	s.mu.Lock()
	s.cache[token] = c
	s.mu.Unlock()
	return &c, nil
}
