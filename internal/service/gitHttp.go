package service

import (
	"crypto/tls"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/ZebraOps/zebra-cicd/internal/model"
)

// gitHttp 里放各平台共用的 HTTP 细节：建请求、发请求、把错误翻成人话。
// 抽出来是因为 browse / sync / probe 三处原来各写一份，超时与错误文案不一致。

func newGitRequest(g model.GitServer, url string) (*http.Request, error) {
	req, err := http.NewRequest(http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	for k, v := range authHeaders(g) {
		req.Header.Set(k, v)
	}
	return req, nil
}

func doGitRequest(req *http.Request) ([]byte, error) {
	client := &http.Client{Timeout: 20 * time.Second}
	// 自建站点自签证书：配置里显式打开才跳过
	if strings.HasPrefix(req.URL.Scheme, "https") && insecureAllowed(req) {
		client.Transport = &http.Transport{TLSClientConfig: &tls.Config{InsecureSkipVerify: true}}
	}

	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("%s", humanizeGitError(err))
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 8<<20))

	switch {
	case resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden:
		return nil, fmt.Errorf("%s", authFailureMessage(requestHasToken(req), resp.StatusCode,
			resp.Header.Get("Content-Type"), body))
	case resp.StatusCode == http.StatusNotFound:
		return nil, fmt.Errorf("接口或项目不存在（404）：检查地址与项目路径")
	case resp.StatusCode >= 300:
		return nil, fmt.Errorf("接口返回 %d：%s", resp.StatusCode, snippet(body))
	}
	return body, nil
}

// requestHasToken 判断请求里是否真的带了凭据（Gitee 走 query，其余走 header）。
func requestHasToken(req *http.Request) bool {
	if req.Header.Get("Authorization") != "" || req.Header.Get("PRIVATE-TOKEN") != "" ||
		req.Header.Get("X-Gitea-Token") != "" {
		return true
	}
	return strings.Contains(req.URL.RawQuery, "access_token=")
}

// looksLikeAPIJSON 判断响应像不像平台 API 自己吐的 JSON。
// GitLab/GitHub/Gitee 的 401 都是 JSON（带 message/error）；前置 nginx/WAF 拒绝时是 HTML。
func looksLikeAPIJSON(contentType string, body []byte) bool {
	ct := strings.ToLower(contentType)
	if strings.Contains(ct, "json") {
		return true
	}
	// 明确是 HTML 才算「被网关/WAF 挡了」。
	// 空响应体 + 无 content-type 的 401 是常见的「令牌不对」，不能判成网关拦截，
	// 否则真正的令牌问题会被误导成「去查 IP 白名单/VPN」。
	if strings.Contains(ct, "html") || strings.Contains(ct, "xml") {
		return false
	}
	t := strings.TrimSpace(string(body))
	if t == "" {
		return true
	}
	if strings.HasPrefix(t, "<") {
		return false
	}
	return strings.HasPrefix(t, "{") || strings.HasPrefix(t, "[")
}

// authFailureMessage 把 401/403 拆成三种真实原因。原来一律报「令牌无效或权限不足」，
// 但网关拦截（HTML 403）和令牌写错处置完全不同：前者要加白名单/连 VPN，后者才去换令牌。
func authFailureMessage(tokenSet bool, code int, contentType string, body []byte) string {
	if !looksLikeAPIJSON(contentType, body) {
		msg := fmt.Sprintf("网关拒绝（%d）：返回的是 HTML 不是平台 API 的 JSON —— 前置 nginx/WAF 直接挡了，"+
			"多半是 IP 白名单或没连公司 VPN/内网", code)
		if !tokenSet {
			msg += "；另外这个站点还没配令牌"
		}
		return msg
	}
	if !tokenSet {
		return fmt.Sprintf("未配置访问令牌（%d）：点「编辑」填入令牌后再试"+
			"（GitLab 需 read_api，GitHub 需 repo，Gitee 需 projects）", code)
	}
	return fmt.Sprintf("认证失败（%d）：令牌无效或权限不足", code)
}

// insecureAllowed 由 gitGet 的调用方通过 header 传进来（避免再改一遍函数签名）
func insecureAllowed(req *http.Request) bool {
	return req.Header.Get("X-Zebra-Insecure") == "1"
}
