package service

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/ZebraOps/zebra-cicd/internal/model"
	"github.com/ZebraOps/zebra-cicd/pkg/log"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/client-go/kubernetes"
)

// ResourceChange 描述一次部署对某个 K8s 资源的实际影响。
//
// 为什么需要：任务状态只有 SUCCESS/FAILED，用户真正想知道的是
// 「这次把哪个 Deployment 的哪个镜像从什么换成了什么」。
type ResourceChange struct {
	Kind      string `json:"kind"`
	Namespace string `json:"namespace"`
	Name      string `json:"name"`
	Action    string `json:"action"` // created / updated / applied
	Before    string `json:"before,omitempty"`
	After     string `json:"after,omitempty"`
}

// deploymentImageFrom 从 unstructured 里取第一个容器的镜像。
//
// 不用 unstructured.NestedSlice：它内部会 DeepCopyJSONValue，而 yaml.v2 解析出来的
// 整数是 int（不是 int64），DeepCopyJSONValue 遇到 int 直接 panic
// （"cannot deep copy int"）——线上表现就是 worker 反复重启同一条任务。
func deploymentImageFrom(obj *unstructured.Unstructured) string {
	if obj == nil || obj.Object == nil {
		return ""
	}
	spec, ok := obj.Object["spec"].(map[string]interface{})
	if !ok {
		return ""
	}
	tmpl, ok := spec["template"].(map[string]interface{})
	if !ok {
		return ""
	}
	podSpec, ok := tmpl["spec"].(map[string]interface{})
	if !ok {
		return ""
	}
	containers, ok := podSpec["containers"].([]interface{})
	if !ok || len(containers) == 0 {
		return ""
	}
	c, ok := containers[0].(map[string]interface{})
	if !ok {
		return ""
	}
	img, _ := c["image"].(string)
	return img
}

// snapshotDeployment 取集群里现有 Deployment 的镜像；不存在返回 ("", false)
func snapshotDeployment(clientset *kubernetes.Clientset, ns, name string) (string, bool) {
	if ns == "" || name == "" {
		return "", false
	}
	dep, err := clientset.AppsV1().Deployments(ns).Get(context.TODO(), name, metav1.GetOptions{})
	if err != nil || dep == nil {
		return "", false
	}
	if len(dep.Spec.Template.Spec.Containers) > 0 {
		return dep.Spec.Template.Spec.Containers[0].Image, true
	}
	return "", true
}

// recordTaskChanges 把改动列表写回任务行（失败只记日志，不影响部署结果）
func (s *DeployService) recordTaskChanges(task *model.DeployTask, changes []ResourceChange) {
	if task == nil || len(changes) == 0 {
		return
	}
	b, err := json.Marshal(changes)
	if err != nil {
		log.S().Errorf("Task %d: 序列化改动记录失败: %v", task.ID, err)
		return
	}
	if err := s.db.Model(&model.DeployTask{}).Where("id = ?", task.ID).
		Update("changes", string(b)).Error; err != nil {
		log.S().Errorf("Task %d: 写入改动记录失败: %v", task.ID, err)
		return
	}
	task.Changes = string(b)
}

// PreviousSuccessFor 找同「应用 × 环境」下、比 taskID 更早的最近一次成功任务。
// 发布页的「回滚上一个版本」就是回滚到它。
func (s *DeployService) PreviousSuccessFor(taskID uint) (*model.DeployTask, error) {
	var cur model.DeployTask
	if err := s.db.First(&cur, taskID).Error; err != nil {
		return nil, fmt.Errorf("任务不存在: %w", err)
	}

	var prev model.DeployTask
	err := s.db.Where("project_id = ? AND env_id = ? AND status = ? AND id < ?",
		cur.ProjectID, cur.EnvID, TaskStatusSuccess, cur.ID).
		Order("id DESC").First(&prev).Error
	if err != nil {
		return nil, nil // 没有更早的成功版本，不是错误
	}
	return &prev, nil
}

// RollbackTask 以源任务的镜像为基础，创建一条跳过构建的回滚任务。
//
// 为什么不是直接 kubectl rollout undo：我们的镜像是「发布时推上去的那个 tag」，
// rollout undo 依赖 Deployment revision 历史，而这份模板是声明式 apply，
// revision 不一定留得住。用镜像回滚更确定，也留有任务记录可追溯。
func (s *DeployService) RollbackTask(sourceID uint, operator string) (*model.DeployTask, error) {
	var src model.DeployTask
	if err := s.db.First(&src, sourceID).Error; err != nil {
		return nil, fmt.Errorf("源任务不存在: %w", err)
	}
	if src.Status != TaskStatusSuccess {
		return nil, fmt.Errorf("只能回滚到成功的版本（任务 #%d 当前是 %s）", src.ID, src.Status)
	}
	if src.ImageTag == "" {
		return nil, fmt.Errorf("任务 #%d 没有记录镜像 tag，无法回滚", src.ID)
	}

	t := &model.DeployTask{
		ProjectID:      src.ProjectID,
		EnvID:          src.EnvID,
		GitRef:         src.GitRef,
		ImageTag:       src.ImageTag,    // 关键：沿用旧镜像，不重新构建
		ImageDigest:    src.ImageDigest, // 同一个镜像的 digest 也沿用，别重新按 tag 解析
		K8sClusterID:   src.K8sClusterID,
		K8sNamespace:   src.K8sNamespace,
		JenkinsJobName: src.JenkinsJobName,
		HarborProject:  src.HarborProject,
		ImageName:      src.ImageName,
		DeploymentName: src.DeploymentName,
		SkipBuild:      true,
		RollbackFrom:   src.ID,
		Operator:       operator,
	}
	if err := s.CreateTask(t); err != nil {
		return nil, err
	}
	return t, nil
}
