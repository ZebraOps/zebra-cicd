package service

import (
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/ZebraOps/zebra-cicd/internal/model"
	"github.com/ZebraOps/zebra-cicd/pkg/log"
	"gorm.io/gorm"
	"gopkg.in/yaml.v2"
)

// 发布快照：每次发布「渲染出来、准备 apply」的整份 YAML。
//
// 为什么在 apply 之前存：现有的 changes 是**事后**从集群拉对象比镜像，
// 只能回答「集群里变成了什么」。真正让人出事的是「我们本来要改成什么」——
// 例如模板里少了一个环境变量、HPA 阈值被顺手改了。这些在 apply 之前就有答案，
// 而且失败任务同样需要看（失败了更想知道当时想部署的是什么）。
type DeployReleaseSnapshot struct {
	ID        uint      `gorm:"primaryKey" json:"id"`
	TaskID    uint      `gorm:"uniqueIndex;comment:任务ID" json:"task_id"`
	ProjectID uint      `gorm:"index;comment:应用ID" json:"project_id"`
	EnvID     uint      `gorm:"index;comment:环境ID" json:"env_id"`
	Content   string    `gorm:"type:text;comment:渲染后的整份 YAML" json:"-"`
	CreatedAt time.Time `json:"created_at"`
}

func (DeployReleaseSnapshot) TableName() string { return "deploy_release_snapshots" }

// SaveReleaseSnapshot 存一份渲染后的快照（失败只记日志：快照是附属信息，不能挡住发布）
func (s *DeployService) SaveReleaseSnapshot(task *model.DeployTask, renderedYAML string) {
	if s.db == nil {
		return
	}
	snap := DeployReleaseSnapshot{
		TaskID:    task.ID,
		ProjectID: task.ProjectID,
		EnvID:     task.EnvID,
		Content:   renderedYAML,
	}
	if err := s.db.Where("task_id = ?", task.ID).Delete(&DeployReleaseSnapshot{}).Error; err != nil {
		log.S().Warnf("Task %d: 清理旧快照失败（继续写入）: %v", task.ID, err)
	}
	if err := s.db.Create(&snap).Error; err != nil {
		log.S().Warnf("Task %d: 保存发布快照失败（不影响发布）: %v", task.ID, err)
	}
}

// splitYAMLDocs 把整份 YAML 拆成「kind/ns/name → 原文」。
// key 用 kind|namespace|name：同名不同类型的资源不会互相覆盖（Service 和 Deployment 可以同名）。
func splitYAMLDocs(content string) map[string]string {
	out := map[string]string{}
	for _, doc := range strings.Split(content, "\n---") {
		doc = strings.TrimSpace(doc)
		if doc == "" || strings.HasPrefix(doc, "#") && !strings.Contains(doc, ":") {
			continue
		}
		var obj map[string]interface{}
		if err := yaml.Unmarshal([]byte(doc), &obj); err != nil {
			continue
		}
		kind, _ := obj["kind"].(string)
		if kind == "" {
			continue
		}
		ns := "default"
		name := ""
		if meta, ok := obj["metadata"].(map[interface{}]interface{}); ok {
			if v, ok := meta["name"].(string); ok {
				name = v
			}
			if v, ok := meta["namespace"].(string); ok && v != "" {
				ns = v
			}
		}
		if name == "" {
			continue
		}
		out[kind+"|"+ns+"|"+name] = doc
	}
	return out
}

// ReleaseDiff 内容级差异：本次发布的渲染快照 vs 上一次成功发布的渲染快照。
//
// 找不到上一次成功快照时（首次发布）返回全部「新增」，而不是报错——
// 首次发布说「全是新的」就是事实。
func (s *DeployService) ReleaseDiff(taskID uint) ([]ResourceChange, error) {
	if s.db == nil {
		return nil, fmt.Errorf("平台数据库不可用")
	}
	var cur DeployReleaseSnapshot
	if err := s.db.Where("task_id = ?", taskID).First(&cur).Error; err != nil {
		if err == gorm.ErrRecordNotFound {
			return nil, fmt.Errorf("这次发布没有快照（可能是快照功能上线前的任务）")
		}
		return nil, err
	}

	var prev DeployReleaseSnapshot
	var prevTask model.DeployTask
	prevFound := s.db.Where(
		"project_id = ? AND env_id = ? AND task_id < ?",
		cur.ProjectID, cur.EnvID, cur.TaskID,
	).Order("task_id DESC").First(&prev).Error == nil
	if prevFound {
		// 只拿「成功过」的那次做基线：失败任务渲染出来的东西可能根本没落到集群
		if err := s.db.Where("id = ? AND status = ?", prev.TaskID, TaskStatusSuccess).First(&prevTask).Error; err != nil {
			prevFound = false
		}
	}

	curDocs := splitYAMLDocs(cur.Content)
	prevDocs := map[string]string{}
	if prevFound {
		prevDocs = splitYAMLDocs(prev.Content)
	}

	keys := make([]string, 0, len(curDocs)+len(prevDocs))
	for k := range curDocs {
		keys = append(keys, k)
	}
	for k := range prevDocs {
		if _, ok := curDocs[k]; !ok {
			keys = append(keys, k)
		}
	}
	sort.Strings(keys)

	changes := make([]ResourceChange, 0, len(keys))
	for _, k := range keys {
		parts := strings.SplitN(k, "|", 3)
		kind, ns, name := parts[0], parts[1], parts[2]
		before, hadBefore := prevDocs[k]
		after, hasAfter := curDocs[k]
		switch {
		case !hadBefore && hasAfter:
			changes = append(changes, ResourceChange{Kind: kind, Namespace: ns, Name: name,
				Action: "created", After: after})
		case hadBefore && !hasAfter:
			changes = append(changes, ResourceChange{Kind: kind, Namespace: ns, Name: name,
				Action: "removed", Before: before})
		case before != after:
			changes = append(changes, ResourceChange{Kind: kind, Namespace: ns, Name: name,
				Action: "updated", Before: before, After: after})
		}
	}
	return changes, nil
}
