package service

import (
	"strings"
	"time"

	"github.com/ZebraOps/zebra-cicd/internal/model"
	"gorm.io/gorm"
)

// AuditService 高危操作审计。写入失败不阻断业务（只记日志），
// 读取支持按人 / 动作 / 集群 / 节点 过滤。
type AuditService struct {
	db *gorm.DB
}

func NewAuditService(db *gorm.DB) *AuditService {
	return &AuditService{db: db}
}

// AuditEntry 一条待写入的审计记录
type AuditEntry struct {
	User       string
	Action     string
	TargetKind string
	Target     string
	ClusterID  uint
	ServerID   uint
	Namespace  string
	Detail     string
	Result     string
	ClientIP   string
}

// 动作常量（前端筛选与后端写入共用同一套值）
const (
	ActionPodTerminal       = "pod.terminal"     // 打开容器终端
	ActionPodUpload         = "pod.upload"       // 上传文件到容器
	ActionPodDownload       = "pod.download"     // 从容器下载文件
	ActionPodExec           = "pod.exec"         // 容器内一次性执行
	ActionPodDelete         = "pod.delete"       // 删除 Pod
	ActionCronJobSuspend    = "cronjob.suspend"  // 暂停/恢复定时任务
	ActionCronJobTrigger    = "cronjob.trigger"  // 手动触发定时任务
	ActionWorkloadRestart   = "workload.restart" // 重启工作负载
	ActionNodeTerminal      = "node.terminal"    // 打开节点 SSH 终端
	ActionNodeUpload        = "node.upload"
	ActionNodeDownload      = "node.download"
	ActionContainerTerminal = "container.terminal" // 进入容器终端（docker exec）
	ActionContainerAction   = "container.action"   // 启动/停止/重启容器
	ActionBatchCommand      = "node.batch_command" // 批量命令
	ActionConfigMapUpdate   = "configmap.update"   // 修改配置字典
	ActionSecretUpdate      = "secret.update"      // 修改密钥（只记键名）
	ActionWorkloadScale     = "workload.scale"     // 调整副本数
	ActionWorkloadResources = "workload.resources" // 修改 requests/limits
)

// Record 写一条审计。失败只写日志，不影响主流程。
func (s *AuditService) Record(e AuditEntry) {
	if s == nil || s.db == nil {
		return
	}
	if e.Result == "" {
		e.Result = "success"
	}
	if e.User == "" {
		e.User = "system"
	}
	// 3 秒内同人 + 同动作 + 同目标的重复记录只留一条：
	// 终端重连、React 开发模式 StrictMode 双挂载都会在瞬间连两次，
	// 每次一条会让审计表里出现成对的重复行，看着像「点了两次」。
	var dup int64
	s.db.Model(&model.AuditLog{}).
		Where(`"user" = ? AND action = ? AND target = ? AND created_at > ?`,
			e.User, e.Action, e.Target, time.Now().Add(-3*time.Second)).
		Count(&dup)
	if dup > 0 {
		return
	}

	log := model.AuditLog{
		User: e.User, Action: e.Action, TargetKind: e.TargetKind, Target: truncate(e.Target, 250),
		ClusterID: e.ClusterID, ServerID: e.ServerID, Namespace: e.Namespace,
		Detail: truncate(e.Detail, 4000), Result: e.Result, ClientIP: e.ClientIP,
		CreatedAt: time.Now(),
	}
	_ = s.db.Create(&log).Error
}

// AuditFilter 查询条件
type AuditFilter struct {
	User         string
	Action       string
	Result       string // success / failed —— 查「被拒绝/失败的操作」时用
	ActionPrefix string // 如 permission. → 只看权限相关的拒绝
	ClusterID    uint
	ServerID     uint
	Since        *time.Time
	Page         int
	Size         int
}

// List 分页查询审计记录
func (s *AuditService) List(f AuditFilter) ([]model.AuditLog, int64, error) {
	q := s.db.Model(&model.AuditLog{})
	if f.User != "" {
		q = q.Where(`"user" LIKE ?`, "%"+f.User+"%")
	}
	if f.Action != "" {
		q = q.Where("action = ?", f.Action)
	}
	if f.Result != "" {
		q = q.Where("result = ?", f.Result)
	}
	if f.ActionPrefix != "" {
		q = q.Where("action LIKE ?", f.ActionPrefix+"%")
	}
	if f.ClusterID > 0 {
		q = q.Where("cluster_id = ?", f.ClusterID)
	}
	if f.ServerID > 0 {
		q = q.Where("server_id = ?", f.ServerID)
	}
	if f.Since != nil {
		q = q.Where("created_at >= ?", *f.Since)
	}
	var total int64
	if err := q.Count(&total).Error; err != nil {
		return nil, 0, err
	}
	if f.Page <= 0 {
		f.Page = 1
	}
	if f.Size <= 0 || f.Size > 200 {
		f.Size = 20
	}
	var list []model.AuditLog
	err := q.Order("created_at DESC").Offset((f.Page - 1) * f.Size).Limit(f.Size).Find(&list).Error
	return list, total, err
}

// Actions 可选动作清单（前端下拉用）
func (s *AuditService) Actions() []string {
	return []string{
		ActionPodTerminal, ActionPodUpload, ActionPodDownload, ActionPodExec, ActionWorkloadRestart,
		ActionNodeTerminal, ActionNodeUpload, ActionNodeDownload,
		ActionContainerTerminal, ActionContainerAction, ActionBatchCommand,
	}
}

func truncate(s string, n int) string {
	if len([]rune(s)) <= n {
		return s
	}
	return string([]rune(s)[:n]) + "…"
}

var _ = strings.TrimSpace
