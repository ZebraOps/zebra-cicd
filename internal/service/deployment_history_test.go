package service

import (
	"testing"

	"github.com/ZebraOps/zebra-cicd/internal/model"
)

func ptr[T any](v T) *T { return &v }

func baseDeployment() *model.ApplicationDeployment {
	return &model.ApplicationDeployment{
		ApplicationDeploymentRequest: model.ApplicationDeploymentRequest{
			ApplicationID:        1,
			EnvironmentID:        2,
			DeploymentTemplateID: ptr[uint](1),
			K8sClusterID:         ptr[uint](1),
			K8sNamespace:         "default",
			BuildSource:          "tag",
		},
	}
}

func TestDeploymentChangeSummary_Create(t *testing.T) {
	got := deploymentChangeSummary(nil, baseDeployment())
	if got == "" || got == "创建配置" {
		t.Fatalf("创建摘要应带上模板/集群/命名空间，实际: %q", got)
	}
}

func TestDeploymentChangeSummary_DetectsPolicyFlips(t *testing.T) {
	before := baseDeployment()
	after := baseDeployment()
	after.HealthCheckAllPods = true
	after.AutoRollbackOnFailure = true

	got := deploymentChangeSummary(before, after)
	if got != "健康检查全部Pod false→true；失败自动回滚 false→true" {
		t.Fatalf("摘要 = %q", got)
	}
}

func TestDeploymentChangeSummary_ReportsNoChange(t *testing.T) {
	before := baseDeployment()
	after := baseDeployment()
	if got := deploymentChangeSummary(before, after); got != "保存（字段无变化）" {
		t.Fatalf("摘要 = %q", got)
	}
}

func TestDeploymentChangeSummary_NamespaceChange(t *testing.T) {
	before := baseDeployment()
	after := baseDeployment()
	after.K8sNamespace = "prod-ns"

	got := deploymentChangeSummary(before, after)
	if got != "命名空间 default→prod-ns" {
		t.Fatalf("摘要 = %q", got)
	}
}
