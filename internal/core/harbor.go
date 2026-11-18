package core

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

// HarborStatusError 表示 Harbor 返回了非 2xx 状态码。
//
// 只把状态码揉进字符串里，调用方就只能靠 err != nil 判断「查不了」，
// 无法再区分「镜像确实不存在（404）」和「鉴权失败/服务异常（401/403/5xx）」。
// 带类型后上层可以用 IsHarborNotFound 做判断，同时对日志保持原有的可读格式。
type HarborStatusError struct {
	StatusCode int
	URL        string
	Body       string
}

func (e *HarborStatusError) Error() string {
	return fmt.Sprintf("harbor API error: status=%d, url=%s, body=%s", e.StatusCode, e.URL, e.Body)
}

// IsHarborNotFound 判断错误是否来自 Harbor 的 404（项目/仓库/artifact 不存在），
// 对部署链路来说等同于「镜像确实没有推送」，而不是「Harbor 查不了」。
func IsHarborNotFound(err error) bool {
	var statusErr *HarborStatusError
	if errors.As(err, &statusErr) {
		return statusErr.StatusCode == http.StatusNotFound
	}
	return false
}

type HarborClient struct {
	baseURL string
	client  *http.Client
}

// basicAuthTransport 给所有出站请求统一加 BasicAuth。
//
// 为什么用 RoundTripper 而不是在每个请求上 SetBasicAuth：
// harbor.go 里有 5+ 处手写 http.NewRequest，漏一处就是「某个接口 401、别的正常」，
// 排查起来极费劲。包在 client 上只改一个地方。
type basicAuthTransport struct {
	user, pass string
	base       http.RoundTripper
}

func (t basicAuthTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	if t.user == "" {
		return t.base.RoundTrip(req)
	}
	// Clone：http.Request 不允许被修改（RoundTripper 契约），必须复制一份
	r := req.Clone(req.Context())
	r.SetBasicAuth(t.user, t.pass)
	return t.base.RoundTrip(r)
}

// NewHarborClient 无认证（本地 registry:2 匿名可读）
func NewHarborClient(baseURL string) *HarborClient {
	return NewHarborClientWithAuth(baseURL, "", "")
}

// NewHarborClientWithAuth 带认证（真实 Harbor）
func NewHarborClientWithAuth(baseURL, user, pass string) *HarborClient {
	// 配置里常写成 zebra-registry:5000（没有 scheme），直接拼进 URL 会被
	// net/http 当成 scheme=http 之外的东西，报错长这样：
	//   Get "zebra-registry:5000/api/v2.0/...": unsupported protocol scheme "zebra-registry"
	// 这里统一补默认协议：本地 registry:2 只开 HTTP，生产接 Harbor 时配置里显式写 https://。
	if baseURL != "" && !strings.Contains(baseURL, "://") {
		baseURL = "http://" + baseURL
	}
	transport := http.DefaultTransport
	if user != "" {
		transport = basicAuthTransport{user: user, pass: pass, base: http.DefaultTransport}
	}
	return &HarborClient{
		baseURL: strings.TrimRight(baseURL, "/"),
		client: &http.Client{
			Timeout:   15 * time.Second,
			Transport: transport,
		},
	}
}

// GetImageTagsViaRegistryAPI 用 Docker Registry V2 协议取 tag 列表。
//
// 本地栈里跑的是 registry:2（不是 Harbor），它没有 /api/v2.0/... 接口，
// 但同样能回答「这个 tag 推没推上去」——/v2/{name}/tags/list。
// 没有这条退路时，只要镜像仓库不是 Harbor，发布链路就永远卡在「镜像验证失败」。
func (h *HarborClient) GetImageTagsViaRegistryAPI(project, repository string) ([]HarborTag, error) {
	u := fmt.Sprintf("%s/v2/%s/%s/tags/list", h.baseURL, project, repository)
	req, err := http.NewRequest("GET", u, nil)
	if err != nil {
		return nil, fmt.Errorf("registry 请求构造失败: url=%s, err=%v", u, err)
	}
	resp, err := h.client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return nil, &HarborStatusError{StatusCode: resp.StatusCode, URL: u, Body: string(body)}
	}

	var payload struct {
		Tags []string `json:"tags"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&payload); err != nil {
		return nil, err
	}

	tags := make([]HarborTag, 0, len(payload.Tags))
	for _, t := range payload.Tags {
		tags = append(tags, HarborTag{Name: t})
	}
	return tags, nil
}

type HarborTag struct {
	Name string `json:"name"`
}

func (h *HarborClient) GetImageTags(project, repository string) ([]HarborTag, error) {
	// Example: /api/v2.0/projects/{project}/repositories/{repository}/artifacts
	u := fmt.Sprintf("%s/api/v2.0/projects/%s/repositories/%s/artifacts", h.baseURL, project, repository)
	req, err := http.NewRequest("GET", u, nil)
	if err != nil {
		return nil, fmt.Errorf("harbor 请求构造失败: url=%s, err=%v", u, err)
	}
	resp, err := h.client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	// 401/403/404/500 的响应体不是 artifact 数组：不校验状态码时，解码碰巧成功就得到空列表，
	// 上层 verifyImageInHarbor 会把「鉴权失败/服务异常」误报成「镜像未推送」。
	// 这里必须把非 2xx 变成带状态码的错误，让调用方区分「查不到」和「查不了」。
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		statusErr := &HarborStatusError{StatusCode: resp.StatusCode, URL: u, Body: string(body)}

		// 404 = 这个端点上根本没有 Harbor API（本地栈跑的是 registry:2），
		// 换 Docker Registry V2 协议再问一次：镜像推没推上去，registry 自己最清楚。
		if resp.StatusCode == http.StatusNotFound {
			if tags, regErr := h.GetImageTagsViaRegistryAPI(project, repository); regErr == nil {
				return tags, nil
			}
		}
		return nil, statusErr
	}

	var data []struct {
		Tags []HarborTag `json:"tags"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&data); err != nil {
		return nil, err
	}
	// flatten tags
	var out []HarborTag
	for _, d := range data {
		out = append(out, d.Tags...)
	}
	return out, nil
}

// GetImageDigest 取某个 tag 对应的 manifest digest（Docker Registry V2 协议）。
//
// 为什么需要它：按 tag 部署时，「发布了什么」和「实际跑的是什么」可能对不上——
// 同一个 tag 可以被重复推送覆盖，节点上 IfNotPresent 还会复用旧镜像。
// 按 digest 部署（repo@sha256:...）之后这两者永远一致。
//
// 多架构镜像拿到的是 manifest list/index 的 digest，kubelet 会自己挑对应架构的 manifest，
// 这正是按 digest 部署想要的行为。
func (h *HarborClient) GetImageDigest(project, repository, tag string) (string, error) {
	u := fmt.Sprintf("%s/v2/%s/%s/manifests/%s", h.baseURL, project, repository, tag)
	req, err := http.NewRequest("GET", u, nil)
	if err != nil {
		return "", fmt.Errorf("registry 请求构造失败: url=%s, err=%v", u, err)
	}
	accepts := []string{
		"application/vnd.docker.distribution.manifest.v2+json",
		"application/vnd.docker.distribution.manifest.list.v2+json",
		"application/vnd.oci.image.manifest.v1+json",
		"application/vnd.oci.image.index.v1+json",
	}
	req.Header.Set("Accept", strings.Join(accepts, ", "))

	resp, err := h.client.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return "", &HarborStatusError{StatusCode: resp.StatusCode, URL: u, Body: string(body)}
	}

	// 标准 registry 会回这个头；自己算一遍作为退路（某些代理会剥掉响应头）
	if dg := resp.Header.Get("Docker-Content-Digest"); dg != "" {
		return dg, nil
	}
	h2 := sha256.New()
	if _, err := io.Copy(h2, resp.Body); err != nil {
		return "", fmt.Errorf("读取 manifest 失败: %w", err)
	}
	return "sha256:" + hex.EncodeToString(h2.Sum(nil)), nil
}
