package core

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"time"
)

type HarborClient struct {
	baseURL string
	client  *http.Client
}

func NewHarborClient(baseURL string) *HarborClient {
	return &HarborClient{
		baseURL: baseURL,
		client: &http.Client{
			Timeout: 15 * time.Second,
		},
	}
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
		return nil, fmt.Errorf("harbor API error: status=%d, url=%s, body=%s", resp.StatusCode, u, string(body))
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
