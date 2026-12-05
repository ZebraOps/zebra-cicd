package service

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/ZebraOps/zebra-cicd/internal/model"
	"github.com/ZebraOps/zebra-cicd/pkg/log"
	"gorm.io/gorm"
)

// deploymentChangeSummary 用「人能看懂」的方式描述这次改了什么。
// 只列真正变了的字段——全量打印会让"改了命名空间"这种关键动作淹没在噪音里。
func deploymentChangeSummary(before, after *model.ApplicationDeployment) string {
	if before == nil {
		parts := []string{}
		if after.DeploymentTemplateID != nil {
			parts = append(parts, fmt.Sprintf("部署模板=%v", *after.DeploymentTemplateID))
		}
		if after.K8sClusterID != nil {
			parts = append(parts, fmt.Sprintf("集群=%v", *after.K8sClusterID))
		}
		if after.K8sNamespace != "" {
			parts = append(parts, fmt.Sprintf("命名空间=%s", after.K8sNamespace))
		}
		if len(parts) == 0 {
			return "创建配置"
		}
		return "创建配置：" + strings.Join(parts, "，")
	}

	changed := []string{}
	num := func(v *uint) string {
		if v == nil {
			return "空"
		}
		return fmt.Sprint(*v)
	}
	str := func(v string) string {
		if strings.TrimSpace(v) == "" {
			return "空"
		}
		return v
	}

	if num(before.DeploymentTemplateID) != num(after.DeploymentTemplateID) {
		changed = append(changed, fmt.Sprintf("部署模板 %s→%s", num(before.DeploymentTemplateID), num(after.DeploymentTemplateID)))
	}
	if num(before.BuildTemplateID) != num(after.BuildTemplateID) {
		changed = append(changed, fmt.Sprintf("构建模板 %s→%s", num(before.BuildTemplateID), num(after.BuildTemplateID)))
	}
	if str(before.BuildSource) != str(after.BuildSource) {
		changed = append(changed, fmt.Sprintf("构建来源 %s→%s", str(before.BuildSource), str(after.BuildSource)))
	}
	if num(before.PlatformCredentialID) != num(after.PlatformCredentialID) {
		changed = append(changed, fmt.Sprintf("平台凭据 %s→%s", num(before.PlatformCredentialID), num(after.PlatformCredentialID)))
	}
	if num(before.K8sClusterID) != num(after.K8sClusterID) {
		changed = append(changed, fmt.Sprintf("集群 %s→%s", num(before.K8sClusterID), num(after.K8sClusterID)))
	}
	if str(before.K8sNamespace) != str(after.K8sNamespace) {
		changed = append(changed, fmt.Sprintf("命名空间 %s→%s", str(before.K8sNamespace), str(after.K8sNamespace)))
	}
	if before.HealthCheckAllPods != after.HealthCheckAllPods {
		changed = append(changed, fmt.Sprintf("健康检查全部Pod %v→%v", before.HealthCheckAllPods, after.HealthCheckAllPods))
	}
	if before.AutoRollbackOnFailure != after.AutoRollbackOnFailure {
		changed = append(changed, fmt.Sprintf("失败自动回滚 %v→%v", before.AutoRollbackOnFailure, after.AutoRollbackOnFailure))
	}
	if strings.TrimSpace(before.Description) != strings.TrimSpace(after.Description) {
		changed = append(changed, "描述")
	}

	if len(changed) == 0 {
		return "保存（字段无变化）"
	}
	return strings.Join(changed, "；")
}

// describeDeployment 一句话描述这份配置的关键参数（用于"创建/删除"这类整条动作）
func describeDeployment(d *model.ApplicationDeployment) string {
	parts := []string{fmt.Sprintf("环境=%d", d.EnvironmentID)}
	if d.DeploymentTemplateID != nil {
		parts = append(parts, fmt.Sprintf("部署模板=%d", *d.DeploymentTemplateID))
	}
	if d.K8sClusterID != nil {
		parts = append(parts, fmt.Sprintf("集群=%d", *d.K8sClusterID))
	}
	if d.K8sNamespace != "" {
		parts = append(parts, "命名空间="+d.K8sNamespace)
	}
	return strings.Join(parts, "，")
}

// recordDeploymentHistory 写一条变更历史。失败只记日志，不影响主流程——
// 审计缺一条比"保存配置失败"危害小得多。
func (s *ApplicationService) recordDeploymentHistory(db *gorm.DB, dep *model.ApplicationDeployment, action, operator string, before *model.ApplicationDeployment) {
	if db == nil {
		db = s.db
	}
	if operator == "" {
		operator = "unknown"
	}
	snapshot, _ := json.Marshal(dep.ApplicationDeploymentRequest)

	summary := deploymentChangeSummary(before, dep)
	if action == "delete" {
		// 删除时传进来的是「删除前的样子」，直接套 diff 会输出"创建配置：…"，读着莫名其妙
		summary = "删除配置：" + describeDeployment(dep)
	}

	hist := &model.ApplicationDeploymentHistory{
		ApplicationDeploymentID: dep.ID,
		ApplicationID:           dep.ApplicationID,
		EnvironmentID:           dep.EnvironmentID,
		Action:                  action,
		Operator:                operator,
		Summary:                 summary,
		Snapshot:                string(snapshot),
	}
	if err := db.Create(hist).Error; err != nil {
		log.S().Warnf("写部署配置变更历史失败（不影响保存）: %v", err)
	}
}

// ListDeploymentHistory 按时间倒序返回某条部署配置的变更历史
func (s *ApplicationService) ListDeploymentHistory(id uint, limit int) ([]model.ApplicationDeploymentHistory, error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	var items []model.ApplicationDeploymentHistory
	err := s.db.Where("application_deployment_id = ?", id).
		Order("id DESC").Limit(limit).Find(&items).Error
	return items, err
}
