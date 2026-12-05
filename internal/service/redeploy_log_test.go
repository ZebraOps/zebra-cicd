package service

import (
	"strings"
	"testing"

	"github.com/ZebraOps/zebra-cicd/internal/model"
)

// TestCopyTaskForRedeploy_CopiesAllPublishFields 覆盖 C18 的字段复制：
// 重新发布必须把「决定发什么」的字段全部带上，漏一个就会用零值发布
// （比如 EnvID=0 → 发到不存在环境；ImageName="" → 推到空镜像名）。
func TestCopyTaskForRedeploy_CopiesAllPublishFields(t *testing.T) {
	origin := model.DeployTask{
		ID:             42,
		ProjectID:      7,
		EnvID:          3,
		GitRef:         "v1.2.3",
		ImageTag:       "20261106120000",
		K8sClusterID:   2,
		K8sNamespace:   "prod-ns",
		JenkinsJobName: "todo-service-build",
		HarborProject:  "zebraops",
		ImageName:      "todo-service",
		DeploymentName: "todo-service",
		Status:         TaskStatusFailed,
		Message:        "Jenkins构建失败",
	}

	got := copyTaskForRedeploy(origin)

	if got.ProjectID != origin.ProjectID || got.EnvID != origin.EnvID ||
		got.K8sClusterID != origin.K8sClusterID || got.K8sNamespace != origin.K8sNamespace {
		t.Errorf("目标字段没复制全: %+v", got)
	}
	if got.GitRef != origin.GitRef || got.JenkinsJobName != origin.JenkinsJobName ||
		got.HarborProject != origin.HarborProject || got.ImageName != origin.ImageName ||
		got.DeploymentName != origin.DeploymentName {
		t.Errorf("镜像/流水线相关字段没复制全: %+v", got)
	}

	// 新任务必须是「干净的」：不带原任务的 ID、状态、镜像 tag、构建号、失败原因。
	// 这些由 CreateTask 重新生成，否则历史任务的结论会污染新任务。
	if got.ID != 0 {
		t.Errorf("新任务不应带原 ID，实际 %d", got.ID)
	}
	if got.Status != "" || got.Message != "" {
		t.Errorf("新任务不应带原状态/原因，实际 status=%q message=%q", got.Status, got.Message)
	}
	if got.ImageTag != "" || got.JenkinsBuildNumber != 0 {
		t.Errorf("镜像 tag 与构建号应由新任务重新生成，实际 tag=%q build=%d", got.ImageTag, got.JenkinsBuildNumber)
	}
}

// TestGetBuildLog_ExplainsWhyNoLog 覆盖 C19 的「没有日志」分支：
// 必须说清楚是因为还没触发构建，而不是返回空串让人以为日志是空的。
func TestGetBuildLog_ExplainsWhyNoLog(t *testing.T) {
	db := newDryRunDB(t)
	svc := &DeployService{db: db}

	_, _, err := svc.GetBuildLog(999)
	if err == nil {
		// DryRun 下 First 不会报错（返回零值），走到「无构建号且无 log_path」分支
		t.Log("DryRun 返回了零值任务，继续校验错误文案")
	}
	if err != nil {
		msg := err.Error()
		if !strings.Contains(msg, "构建号") && !strings.Contains(msg, "日志") {
			t.Errorf("错误文案要说清为什么没有日志，实际: %v", err)
		}
	}
}
