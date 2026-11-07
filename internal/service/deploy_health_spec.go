package service

import (
	"context"
	"fmt"
	"strconv"
	"strings"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/client-go/kubernetes"
)

// healthCheckSpec 一次健康检查的全部判定条件。
// 之前只有 URL：状态码认死 2xx、不看响应体、不能带请求头。
// 真实服务里「503 = 还没就绪」「200 但 body 必需有 ok」「要带 Authorization」都很常见。
type healthCheckSpec struct {
	Type           string
	URL            string
	ExpectedStatus string // "200" / "200-299" / "200,204" / "200,300-399"；空 = 200-299
	BodyContains   string
	Headers        string // 每行 "Key: Value"
	AllPods        bool
}

// parseExpectedStatus 把用户写的期望状态码编译成匹配函数。
// 语法：逗号分隔的单个码或区间；留空等价 200-299。
func parseExpectedStatus(spec string) (func(int) bool, string, error) {
	spec = strings.TrimSpace(spec)
	if spec == "" {
		return func(c int) bool { return c >= 200 && c < 300 }, "200-299", nil
	}

	type span struct{ lo, hi int }
	spans := []span{}
	for _, part := range strings.Split(spec, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		if strings.Contains(part, "-") {
			bounds := strings.SplitN(part, "-", 2)
			lo, err1 := strconv.Atoi(strings.TrimSpace(bounds[0]))
			hi, err2 := strconv.Atoi(strings.TrimSpace(bounds[1]))
			if err1 != nil || err2 != nil || lo > hi || lo < 100 || hi > 599 {
				return nil, "", fmt.Errorf("期望状态码写法不合法：%q（示例 200 / 200-299 / 200,204）", part)
			}
			spans = append(spans, span{lo, hi})
			continue
		}
		code, err := strconv.Atoi(part)
		if err != nil || code < 100 || code > 599 {
			return nil, "", fmt.Errorf("期望状态码写法不合法：%q（示例 200 / 200-299 / 200,204）", part)
		}
		spans = append(spans, span{code, code})
	}
	if len(spans) == 0 {
		return nil, "", fmt.Errorf("期望状态码写法不合法：%q", spec)
	}

	matcher := func(code int) bool {
		for _, s := range spans {
			if code >= s.lo && code <= s.hi {
				return true
			}
		}
		return false
	}
	return matcher, spec, nil
}

// parseHealthHeaders 解析「每行一个 Key: Value」的请求头。
// 支持 "Key: Value" 和 "Key=Value"，忽略空行与 # 注释。
func parseHealthHeaders(text string) map[string]string {
	out := map[string]string{}
	for _, line := range strings.Split(text, "\n") {
		line = strings.TrimSpace(strings.TrimSuffix(line, "\r"))
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		sep := ":"
		if !strings.Contains(line, ":") && strings.Contains(line, "=") {
			sep = "="
		}
		parts := strings.SplitN(line, sep, 2)
		if len(parts) != 2 {
			continue
		}
		k := strings.TrimSpace(parts[0])
		v := strings.TrimSpace(parts[1])
		if k != "" {
			out[k] = v
		}
	}
	return out
}

// proxyHTTP 经 API Server 的 Pod proxy 发 GET，返回状态码与响应体。
//
// 不用 ProxyGet 的原因：它把非 2xx 变成 error，拿不到状态码，
// 也就没法判断「期望 503」这种约定。
func proxyHTTP(ctx context.Context, clientset kubernetes.Interface, ns, pod string, port int, path string, headers map[string]string) (int, string, error) {
	req := clientset.CoreV1().RESTClient().Get().
		AbsPath(fmt.Sprintf("/api/v1/namespaces/%s/pods/%s:%d/proxy%s", ns, pod, port, path))
	for k, v := range headers {
		req = req.SetHeader(k, v)
	}

	raw, err := req.DoRaw(ctx)
	if err != nil {
		// 非 2xx 会以 StatusError 返回，状态码仍在里面
		if statusErr, ok := err.(*apierrors.StatusError); ok && statusErr.ErrStatus.Code != 0 {
			return int(statusErr.ErrStatus.Code), string(raw), nil
		}
		return 0, "", err
	}
	return 200, string(raw), nil
}
