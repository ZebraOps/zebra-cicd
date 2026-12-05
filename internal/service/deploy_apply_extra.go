package service

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strings"

	"github.com/ZebraOps/zebra-cicd/internal/model"
	"github.com/ZebraOps/zebra-cicd/pkg/log"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/dynamic"
)

// gvrForKind 把 kind 映射到 GVR。
//
// 只登记「运维实际会部署」的类型。没登记的返回 false，调用方按不支持处理并给出明确告警，
// 而不是像以前那样默默跳过——默默跳过意味着用户以为部署成功了。
func gvrForKind(kind string) (schema.GroupVersionResource, bool) {
	switch strings.ToLower(kind) {
	// Deployment 原来走手搓 ApplyConfiguration 的专用路径，会把模板里的
	// resources/探针/volumes 丢掉；现在统一走整份 SSA，所以这里要登记。
	case "deployment":
		return schema.GroupVersionResource{Group: "apps", Version: "v1", Resource: "deployments"}, true
	case "statefulset":
		return schema.GroupVersionResource{Group: "apps", Version: "v1", Resource: "statefulsets"}, true
	case "daemonset":
		return schema.GroupVersionResource{Group: "apps", Version: "v1", Resource: "daemonsets"}, true
	case "cronjob":
		return schema.GroupVersionResource{Group: "batch", Version: "v1", Resource: "cronjobs"}, true
	case "job":
		return schema.GroupVersionResource{Group: "batch", Version: "v1", Resource: "jobs"}, true
	case "ingress":
		return schema.GroupVersionResource{Group: "networking.k8s.io", Version: "v1", Resource: "ingresses"}, true
	case "horizontalpodautoscaler":
		return schema.GroupVersionResource{Group: "autoscaling", Version: "v2", Resource: "horizontalpodautoscalers"}, true
	case "secret":
		return schema.GroupVersionResource{Group: "", Version: "v1", Resource: "secrets"}, true
	case "persistentvolumeclaim":
		return schema.GroupVersionResource{Group: "", Version: "v1", Resource: "persistentvolumeclaims"}, true
	case "serviceaccount":
		return schema.GroupVersionResource{Group: "", Version: "v1", Resource: "serviceaccounts"}, true
	case "poddisruptionbudget":
		return schema.GroupVersionResource{Group: "policy", Version: "v1", Resource: "poddisruptionbudgets"}, true
	}
	return schema.GroupVersionResource{}, false
}

// applyUnstructured 用 Server-Side Apply 提交任意资源；dryRun=true 时只校验不落库。
func (s *DeployService) applyUnstructured(dyn dynamic.Interface, obj *unstructured.Unstructured, dryRun bool) error {
	gvr, ok := gvrForKind(obj.GetKind())
	if !ok {
		return fmt.Errorf("不支持的资源类型 %s（目前支持 Deployment/Service/ConfigMap/Namespace/StatefulSet/DaemonSet/CronJob/Job/Ingress/HPA/Secret/PVC/ServiceAccount/PDB）", obj.GetKind())
	}

	payload, err := json.Marshal(obj.Object)
	if err != nil {
		return fmt.Errorf("序列化 %s 失败: %v", obj.GetKind(), err)
	}

	force := true
	opts := metav1.PatchOptions{FieldManager: "zebra-cicd-controller", Force: &force}
	if dryRun {
		opts.DryRun = []string{metav1.DryRunAll}
	}

	_, err = dyn.Resource(gvr).Namespace(obj.GetNamespace()).
		Patch(context.TODO(), obj.GetName(), types.ApplyPatchType, payload, opts)
	if err != nil {
		return fmt.Errorf("apply %s %s/%s 失败: %v", obj.GetKind(), obj.GetNamespace(), obj.GetName(), err)
	}
	return nil
}

// configMapDiff 比较 ConfigMap 的 key 变化，返回一句人能看懂的说明。
func configMapDiff(before, after map[string]string) string {
	if before == nil {
		return fmt.Sprintf("新建，%d 个 key", len(after))
	}
	added, removed, changed := []string{}, []string{}, []string{}
	for k, v := range after {
		if old, ok := before[k]; !ok {
			added = append(added, k)
		} else if old != v {
			changed = append(changed, k)
		}
	}
	for k := range before {
		if _, ok := after[k]; !ok {
			removed = append(removed, k)
		}
	}
	if len(added)+len(removed)+len(changed) == 0 {
		return "内容无变化"
	}
	sort.Strings(added)
	sort.Strings(removed)
	sort.Strings(changed)
	parts := []string{}
	if len(added) > 0 {
		parts = append(parts, "新增 "+strings.Join(added, ","))
	}
	if len(changed) > 0 {
		parts = append(parts, "修改 "+strings.Join(changed, ","))
	}
	if len(removed) > 0 {
		parts = append(parts, "删除 "+strings.Join(removed, ","))
	}
	return strings.Join(parts, "；")
}

// serviceSummary 概要描述 Service 类型与端口，用于改动记录
func serviceSummary(svc *corev1.Service) string {
	if svc == nil {
		return ""
	}
	ports := make([]string, 0, len(svc.Spec.Ports))
	for _, p := range svc.Spec.Ports {
		ports = append(ports, fmt.Sprintf("%d→%d/%s", p.Port, p.TargetPort.IntVal, p.Protocol))
	}
	if len(ports) == 0 {
		return fmt.Sprintf("type=%s", svc.Spec.Type)
	}
	return fmt.Sprintf("type=%s ports=%s", svc.Spec.Type, strings.Join(ports, ","))
}

// nsOrDefault 资源没写 namespace 时回落到任务的目标命名空间；task 为 nil 时用 default。
func nsOrDefault(ns string, task *model.DeployTask) string {
	if ns != "" {
		return ns
	}
	if task != nil && task.K8sNamespace != "" {
		return task.K8sNamespace
	}
	return "default"
}

func logApplied(kind, ns, name string) {
	log.S().Infof("Applied %s %s/%s", kind, ns, name)
}
