package service

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/ZebraOps/zebra-cicd/internal/model"
	"github.com/ZebraOps/zebra-cicd/pkg/timeutil"
	"gorm.io/gorm"
)

// GitServerService 代码仓库服务（站点 + 凭证）的增删改查与连通性测试
type GitServerService struct {
	db *gorm.DB
}

func NewGitServerService(db *gorm.DB) *GitServerService {
	return &GitServerService{db: db}
}

func (s *GitServerService) List(keyword string) ([]model.GitServerView, error) {
	q := s.db.Model(&model.GitServer{})
	if keyword != "" {
		like := "%" + keyword + "%"
		q = q.Where("name ILIKE ? OR api_url ILIKE ?", like, like)
	}
	var rows []model.GitServer
	if err := q.Order("id ASC").Find(&rows).Error; err != nil {
		return nil, err
	}
	out := make([]model.GitServerView, 0, len(rows))
	for _, r := range rows {
		out = append(out, r.ToView())
	}
	return out, nil
}

func (s *GitServerService) Get(id uint) (*model.GitServer, error) {
	var g model.GitServer
	if err := s.db.First(&g, id).Error; err != nil {
		return nil, fmt.Errorf("代码仓库配置不存在")
	}
	return &g, nil
}

func (s *GitServerService) Create(in *model.GitServer) error {
	if err := normalizeGitServer(in); err != nil {
		return err
	}
	return s.db.Create(in).Error
}

// Update 显式逐字段赋值。
// 用 Save/Updates(struct) 的教训：往表里加字段后，更新路径漏字段会表现为
// "保存成功但改了没生效"，这个坑在部署配置上踩过三次。
func (s *GitServerService) Update(id uint, in *model.GitServer) (*model.GitServer, error) {
	cur, err := s.Get(id)
	if err != nil {
		return nil, err
	}
	if err := normalizeGitServer(in); err != nil {
		return nil, err
	}

	cur.Name = in.Name
	cur.DeployType = in.DeployType
	cur.Platform = in.Platform
	cur.APIURL = in.APIURL
	cur.WebURL = in.WebURL
	cur.Username = in.Username
	cur.DefaultBranch = in.DefaultBranch
	cur.InsecureSkipVerify = in.InsecureSkipVerify
	cur.Description = in.Description
	cur.Status = in.Status
	// token 留空表示"不修改"，避免编辑时把已存的令牌清掉
	if in.Token != "" {
		cur.Token = in.Token
	}

	if err := s.db.Save(cur).Error; err != nil {
		return nil, err
	}
	return cur, nil
}

func (s *GitServerService) Delete(id uint) error {
	return s.db.Delete(&model.GitServer{}, id).Error
}

func normalizeGitServer(g *model.GitServer) error {
	g.Name = strings.TrimSpace(g.Name)
	g.APIURL = strings.TrimRight(strings.TrimSpace(g.APIURL), "/")
	g.WebURL = strings.TrimRight(strings.TrimSpace(g.WebURL), "/")
	g.Platform = strings.ToLower(strings.TrimSpace(g.Platform))
	g.DeployType = strings.ToLower(strings.TrimSpace(g.DeployType))
	if g.Name == "" {
		return fmt.Errorf("名称必填")
	}
	if g.Platform == "" {
		return fmt.Errorf("平台类型必填")
	}
	if g.DeployType == "" {
		g.DeployType = "cloud"
	}
	if g.DeployType != "local" && g.DeployType != "cloud" {
		return fmt.Errorf("部署形态只能是 local 或 cloud")
	}
	// 云上没填地址时按平台补官方地址，少一个填错的机会
	if g.APIURL == "" {
		switch g.Platform {
		case "github":
			g.APIURL = "https://api.github.com"
		case "gitee":
			g.APIURL = "https://gitee.com/api/v5"
		default:
			return fmt.Errorf("API 地址必填（自建站点请填到根域名，如 https://gitlab.example.com）")
		}
	}
	// 把「网页地址」纠正成「API 地址」：用户很自然会填 https://github.com，
	// 那是网页，API 在 https://api.github.com，否则探测会返回 406（实测）
	lower := strings.ToLower(g.APIURL)
	if g.Platform == "github" && (lower == "https://github.com" || lower == "http://github.com" ||
		lower == "https://www.github.com" || lower == "github.com") {
		g.APIURL = "https://api.github.com"
	}
	if g.DefaultBranch == "" {
		g.DefaultBranch = "main"
	}
	if g.Status == "" {
		g.Status = "active"
	}
	return nil
}

// GitProbeResult 连通性测试结果
type GitProbeResult struct {
	OK        bool   `json:"ok"`
	Message   string `json:"message"`
	LatencyMS int64  `json:"latency_ms"`
	Account   string `json:"account,omitempty"`
	APIURL    string `json:"api_url"`
}

// TestByID 用库里已保存的配置+令牌测一次，并把结果记回该行
func (s *GitServerService) TestByID(id uint) (*GitProbeResult, error) {
	g, err := s.Get(id)
	if err != nil {
		return nil, err
	}
	res := probeGitServer(*g)
	g.LastTestAt = timeutil.Now()
	g.LastTestOK = res.OK
	g.LastTestMsg = res.Message
	if err := s.db.Model(&model.GitServer{}).Where("id = ?", id).Updates(map[string]interface{}{
		"last_test_at": g.LastTestAt, "last_test_ok": res.OK, "last_test_msg": res.Message,
	}).Error; err != nil {
		// 记结果失败不影响测试本身
		return res, nil
	}
	return res, nil
}

// TestDraft 表单里还没保存时先测一把。
// 令牌留空且给了 id 的，用库里已存的令牌（编辑场景不用重填）。
func (s *GitServerService) TestDraft(in *model.GitServer, id uint) (*GitProbeResult, error) {
	cfg := *in
	if cfg.Token == "" && id > 0 {
		if stored, err := s.Get(id); err == nil {
			cfg.Token = stored.Token
		}
	}
	if err := normalizeGitServer(&cfg); err != nil {
		return &GitProbeResult{OK: false, Message: err.Error()}, nil
	}
	return probeGitServer(cfg), nil
}

// probeGitServer 按平台调各自的"当前用户"接口：
// 200 + 有账号名 = 地址和令牌都对；401 = 令牌不对；其它 = 地址不对或网络不通。
func probeGitServer(g model.GitServer) *GitProbeResult {
	start := time.Now()
	res := &GitProbeResult{APIURL: g.APIURL}

	url, hdr := probeEndpoint(g)
	if url == "" {
		res.Message = fmt.Sprintf("暂不支持测试平台 %q", g.Platform)
		res.LatencyMS = time.Since(start).Milliseconds()
		return res
	}

	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		res.Message = fmt.Sprintf("请求构造失败: %v", err)
		res.LatencyMS = time.Since(start).Milliseconds()
		return res
	}
	for k, v := range hdr {
		req.Header.Set(k, v)
	}

	client := &http.Client{}
	if g.InsecureSkipVerify {
		client.Transport = &http.Transport{TLSClientConfig: &tls.Config{InsecureSkipVerify: true}}
	}

	resp, err := client.Do(req)
	res.LatencyMS = time.Since(start).Milliseconds()
	if err != nil {
		res.Message = humanizeGitError(err)
		return res
	}
	defer resp.Body.Close()

	body, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))

	if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
		res.Message = authFailureMessage(strings.TrimSpace(g.Token) != "", resp.StatusCode,
			resp.Header.Get("Content-Type"), body)
		return res
	}
	if resp.StatusCode >= 300 {
		hint := ""
		if resp.StatusCode == 404 || resp.StatusCode == 406 {
			hint = "（看起来填的是网页地址：GitHub 请用 https://api.github.com，GitLab 用站点根域名）"
		}
		res.Message = fmt.Sprintf("接口返回 %d%s：%s", resp.StatusCode, hint, snippet(body))
		return res
	}

	var payload map[string]interface{}
	_ = json.Unmarshal(body, &payload)
	account := firstString(payload, "username", "login", "name", "email")
	res.OK = true
	if account != "" {
		res.Account = account
		res.Message = fmt.Sprintf("连通正常（账号 %s，%dms）", account, res.LatencyMS)
	} else {
		res.Message = fmt.Sprintf("连通正常（%dms）", res.LatencyMS)
	}
	return res
}

func probeEndpoint(g model.GitServer) (string, map[string]string) {
	base := strings.TrimRight(g.APIURL, "/")
	token := strings.TrimSpace(g.Token)
	switch g.Platform {
	case "gitlab":
		// 允许填到根域名，也允许直接填 .../api/v4
		if !strings.Contains(base, "/api/") {
			base += "/api/v4"
		}
		return base + "/user", map[string]string{"PRIVATE-TOKEN": token}
	case "github":
		if base == "" {
			base = "https://api.github.com"
		}
		return base + "/user", map[string]string{
			"Authorization": "Bearer " + token,
			"Accept":        "application/vnd.github+json",
		}
	case "gitee":
		if !strings.Contains(base, "/api/") {
			base = "https://gitee.com/api/v5"
		}
		return base + "/user?access_token=" + token, nil
	case "gitea":
		if !strings.Contains(base, "/api/") {
			base += "/api/v1"
		}
		return base + "/user", map[string]string{"Authorization": "token " + token}
	case "other":
		return base, map[string]string{"Authorization": "Bearer " + token}
	}
	return "", nil
}

func humanizeGitError(err error) string {
	msg := err.Error()
	switch {
	case strings.Contains(msg, "no such host"):
		return "域名解析失败：地址写错了，或该网络下访问不到"
	case strings.Contains(msg, "connection refused"):
		return "连接被拒绝：端口不通或被防火墙拦了"
	case strings.Contains(msg, "timeout"), strings.Contains(msg, "deadline exceeded"):
		return "请求超时：网络不通或站点没响应（8s）"
	case strings.Contains(msg, "certificate"):
		return "TLS 证书校验失败：自建站点自签证书请打开「跳过证书校验」"
	}
	return "请求失败：" + msg
}

func snippet(b []byte) string {
	s := strings.TrimSpace(string(b))
	if len(s) > 160 {
		return s[:160] + "…"
	}
	return s
}

func firstString(m map[string]interface{}, keys ...string) string {
	for _, k := range keys {
		if v, ok := m[k]; ok {
			if s, ok := v.(string); ok && s != "" {
				return s
			}
		}
	}
	return ""
}
