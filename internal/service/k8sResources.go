package service

import (
	"context"
	"fmt"
	"strings"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"
)

// ContainerResource 一个容器的资源声明（空字符串表示未设置）
type ContainerResource struct {
	Name           string `json:"name"`
	Image          string `json:"image"`
	RequestCPU     string `json:"request_cpu"`
	RequestMemory  string `json:"request_memory"`
	LimitCPU       string `json:"limit_cpu"`
	LimitMemory    string `json:"limit_memory"`
	RequestMissing bool   `json:"request_missing"` // 没有 requests → HPA 算不出利用率、调度器按 0 算
}

// WorkloadResources 工作负载的资源视图
type WorkloadResources struct {
	Kind       string              `json:"kind"`
	Name       string              `json:"name"`
	Namespace  string              `json:"namespace"`
	Init       []ContainerResource `json:"init"`
	Containers []ContainerResource `json:"containers"`
	Warnings   []string            `json:"warnings"`
}

// ResourceEdit 提交上来的单容器资源
type ResourceEdit struct {
	Name          string `json:"name"`
	RequestCPU    string `json:"request_cpu"`
	RequestMemory string `json:"request_memory"`
	LimitCPU      string `json:"limit_cpu"`
	LimitMemory   string `json:"limit_memory"`
}

// ResourceEditResult 编辑结果
type ResourceEditResult struct {
	Applied  bool     `json:"applied"`
	DryRun   bool     `json:"dry_run"`
	Changed  []string `json:"changed"` // 哪些容器的哪项变了
	Warnings []string `json:"warnings"`
	Message  string   `json:"message"`
}

func toContainerResource(c corev1.Container) ContainerResource {
	r := ContainerResource{Name: c.Name, Image: c.Image}
	if q, ok := c.Resources.Requests[corev1.ResourceCPU]; ok {
		r.RequestCPU = q.String()
	}
	if q, ok := c.Resources.Requests[corev1.ResourceMemory]; ok {
		r.RequestMemory = q.String()
	}
	if q, ok := c.Resources.Limits[corev1.ResourceCPU]; ok {
		r.LimitCPU = q.String()
	}
	if q, ok := c.Resources.Limits[corev1.ResourceMemory]; ok {
		r.LimitMemory = q.String()
	}
	r.RequestMissing = r.RequestCPU == "" && r.RequestMemory == ""
	return r
}

// GetWorkloadResources 读取工作负载各容器的 requests / limits
func (s *K8SService) GetWorkloadResources(clusterID uint, namespace, kind, name string) (*WorkloadResources, error) {
	cs, err := s.clientset(clusterID)
	if err != nil {
		return nil, err
	}
	spec, canonical, err := workloadPodSpec(cs, namespace, kind, name)
	if err != nil {
		return nil, err
	}
	out := &WorkloadResources{Kind: canonical, Name: name, Namespace: namespace, Containers: []ContainerResource{}, Init: []ContainerResource{}}
	missing := 0
	for _, c := range spec.Containers {
		r := toContainerResource(c)
		if r.RequestMissing {
			missing++
		}
		out.Containers = append(out.Containers, r)
	}
	for _, c := range spec.InitContainers {
		out.Init = append(out.Init, toContainerResource(c))
	}
	if missing > 0 {
		out.Warnings = append(out.Warnings, fmt.Sprintf("%d 个容器没有设置 requests：HPA 算不出利用率（会显示 ?/xx%%）、调度器按 0 计算，节点可能超卖", missing))
	}
	return out, nil
}

// UpdateWorkloadResources 修改容器的 requests / limits。
// 只动 resources 字段，其余字段原样提交，避免覆盖别人的改动。
func (s *K8SService) UpdateWorkloadResources(clusterID uint, namespace, kind, name string, edits []ResourceEdit, dryRun bool) (*ResourceEditResult, error) {
	cs, err := s.clientset(clusterID)
	if err != nil {
		return nil, err
	}
	res := &ResourceEditResult{DryRun: dryRun, Changed: []string{}, Warnings: []string{}}

	// 先做一次纯本地校验：数量格式、limits >= requests
	type parsed struct {
		name             string
		reqCPU, reqMem   *resource.Quantity
		limCPU, limMem   *resource.Quantity
		reqCPUS, reqMemS string
		limCPUS, limMemS string
	}
	parsedEdits := make([]parsed, 0, len(edits))
	for _, e := range edits {
		p := parsed{name: e.Name, reqCPUS: e.RequestCPU, reqMemS: e.RequestMemory, limCPUS: e.LimitCPU, limMemS: e.LimitMemory}
		var err error
		if p.reqCPU, err = parseQty(e.RequestCPU, "requests.cpu", e.Name); err != nil {
			return nil, err
		}
		if p.reqMem, err = parseQty(e.RequestMemory, "requests.memory", e.Name); err != nil {
			return nil, err
		}
		if p.limCPU, err = parseQty(e.LimitCPU, "limits.cpu", e.Name); err != nil {
			return nil, err
		}
		if p.limMem, err = parseQty(e.LimitMemory, "limits.memory", e.Name); err != nil {
			return nil, err
		}
		// limits 不能小于 requests，否则 K8s 会拒绝
		if p.reqCPU != nil && p.limCPU != nil && p.limCPU.Cmp(*p.reqCPU) < 0 {
			return nil, fmt.Errorf("容器 %s 的 limits.cpu（%s）小于 requests.cpu（%s）", e.Name, e.LimitCPU, e.RequestCPU)
		}
		if p.reqMem != nil && p.limMem != nil && p.limMem.Cmp(*p.reqMem) < 0 {
			return nil, fmt.Errorf("容器 %s 的 limits.memory（%s）小于 requests.memory（%s）", e.Name, e.LimitMemory, e.RequestMemory)
		}
		parsedEdits = append(parsedEdits, p)
	}

	opts := metav1.UpdateOptions{}
	if dryRun {
		opts.DryRun = []string{metav1.DryRunAll}
	}

	// 按 kind 走各自的更新
	apply := func(containers []corev1.Container) []string {
		changed := []string{}
		for i := range containers {
			for _, p := range parsedEdits {
				if containers[i].Name != p.name {
					continue
				}
				before := toContainerResource(containers[i])
				if containers[i].Resources.Requests == nil {
					containers[i].Resources.Requests = corev1.ResourceList{}
				}
				if containers[i].Resources.Limits == nil {
					containers[i].Resources.Limits = corev1.ResourceList{}
				}
				setOrDel(containers[i].Resources.Requests, corev1.ResourceCPU, p.reqCPU)
				setOrDel(containers[i].Resources.Requests, corev1.ResourceMemory, p.reqMem)
				setOrDel(containers[i].Resources.Limits, corev1.ResourceCPU, p.limCPU)
				setOrDel(containers[i].Resources.Limits, corev1.ResourceMemory, p.limMem)
				after := toContainerResource(containers[i])
				if before.RequestCPU != after.RequestCPU {
					changed = append(changed, fmt.Sprintf("%s requests.cpu %s → %s", p.name, orDash(before.RequestCPU), orDash(after.RequestCPU)))
				}
				if before.RequestMemory != after.RequestMemory {
					changed = append(changed, fmt.Sprintf("%s requests.memory %s → %s", p.name, orDash(before.RequestMemory), orDash(after.RequestMemory)))
				}
				if before.LimitCPU != after.LimitCPU {
					changed = append(changed, fmt.Sprintf("%s limits.cpu %s → %s", p.name, orDash(before.LimitCPU), orDash(after.LimitCPU)))
				}
				if before.LimitMemory != after.LimitMemory {
					changed = append(changed, fmt.Sprintf("%s limits.memory %s → %s", p.name, orDash(before.LimitMemory), orDash(after.LimitMemory)))
				}
			}
		}
		return changed
	}

	switch strings.ToLower(kind) {
	case "deployment", "deploy":
		w, err := cs.AppsV1().Deployments(namespace).Get(context.Background(), name, metav1.GetOptions{})
		if err != nil {
			return nil, fmt.Errorf("获取 Deployment %s 失败: %w", name, err)
		}
		res.Changed = apply(w.Spec.Template.Spec.Containers)
		if len(res.Changed) == 0 {
			res.Message = "内容没有变化"
			return res, nil
		}
		if _, err := cs.AppsV1().Deployments(namespace).Update(context.Background(), w, opts); err != nil {
			return nil, fmt.Errorf("更新资源限制失败: %w", err)
		}
	case "statefulset", "sts":
		w, err := cs.AppsV1().StatefulSets(namespace).Get(context.Background(), name, metav1.GetOptions{})
		if err != nil {
			return nil, fmt.Errorf("获取 StatefulSet %s 失败: %w", name, err)
		}
		res.Changed = apply(w.Spec.Template.Spec.Containers)
		if len(res.Changed) == 0 {
			res.Message = "内容没有变化"
			return res, nil
		}
		if _, err := cs.AppsV1().StatefulSets(namespace).Update(context.Background(), w, opts); err != nil {
			return nil, fmt.Errorf("更新资源限制失败: %w", err)
		}
	default:
		return nil, fmt.Errorf("暂不支持修改 %s 的资源（只支持 Deployment / StatefulSet）", kind)
	}

	res.Applied = !dryRun
	if dryRun {
		res.Message = "校验通过（集群侧 DryRun，未落盘）"
	} else {
		res.Message = "已更新，滚动重建后生效"
		res.Warnings = append(res.Warnings, "修改 requests/limits 会触发 Pod 重建（滚动进行），期间副本会短暂减少")
	}
	return res, nil
}

func parseQty(v, field, container string) (*resource.Quantity, error) {
	v = strings.TrimSpace(v)
	if v == "" {
		return nil, nil
	}
	q, err := resource.ParseQuantity(v)
	if err != nil {
		return nil, fmt.Errorf("容器 %s 的 %s 格式不对：%s（CPU 用 100m/1，内存用 128Mi/1Gi）", container, field, v)
	}
	return &q, nil
}

func setOrDel(m corev1.ResourceList, name corev1.ResourceName, q *resource.Quantity) {
	if q == nil {
		delete(m, name)
		return
	}
	m[name] = *q
}

func orDash(s string) string {
	if s == "" {
		return "未设置"
	}
	return s
}

// workloadPodSpec 取工作负载的 Pod 模板（用于只读视图）
func workloadPodSpec(cs *kubernetes.Clientset, namespace, kind, name string) (*corev1.PodSpec, string, error) {
	ctx := context.Background()
	switch strings.ToLower(kind) {
	case "deployment", "deploy":
		w, err := cs.AppsV1().Deployments(namespace).Get(ctx, name, metav1.GetOptions{})
		if err != nil {
			return nil, "", fmt.Errorf("获取 Deployment %s 失败: %w", name, err)
		}
		return &w.Spec.Template.Spec, "Deployment", nil
	case "statefulset", "sts":
		w, err := cs.AppsV1().StatefulSets(namespace).Get(ctx, name, metav1.GetOptions{})
		if err != nil {
			return nil, "", fmt.Errorf("获取 StatefulSet %s 失败: %w", name, err)
		}
		return &w.Spec.Template.Spec, "StatefulSet", nil
	case "daemonset", "ds":
		w, err := cs.AppsV1().DaemonSets(namespace).Get(ctx, name, metav1.GetOptions{})
		if err != nil {
			return nil, "", fmt.Errorf("获取 DaemonSet %s 失败: %w", name, err)
		}
		return &w.Spec.Template.Spec, "DaemonSet", nil
	}
	return nil, "", fmt.Errorf("暂不支持 %s 的资源视图（支持 Deployment / StatefulSet / DaemonSet）", kind)
}
