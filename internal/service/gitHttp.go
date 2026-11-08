package service

import (
	"crypto/tls"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/ZebraOps/ZebraCICD/internal/model"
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
		return nil, fmt.Errorf("认证失败（%d）：令牌无效或权限不足", resp.StatusCode)
	case resp.StatusCode == http.StatusNotFound:
		return nil, fmt.Errorf("接口或项目不存在（404）：检查地址与项目路径")
	case resp.StatusCode >= 300:
		return nil, fmt.Errorf("接口返回 %d：%s", resp.StatusCode, snippet(body))
	}
	return body, nil
}

// insecureAllowed 由 gitGet 的调用方通过 header 传进来（避免再改一遍函数签名）
func insecureAllowed(req *http.Request) bool {
	return req.Header.Get("X-Zebra-Insecure") == "1"
}
