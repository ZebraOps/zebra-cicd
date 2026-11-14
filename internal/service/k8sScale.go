package service

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"time"

	autoscalingv2 "k8s.io/api/autoscaling/v2"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"
)

// HPAItem 自动伸缩配置
type HPAItem struct {
	Name        string `json:"name"`
	Namespace   string `json:"namespace"`
	TargetKind  string `json:"target_kind"`
	TargetName  string `json:"target_name"`
	MinReplicas int32  `json:"min_replicas"`
	MaxReplicas int32  `json:"max_replicas"`
	// CPUTarget 现有 CPU 利用率阈值；非 CPU 指标时为 0，前端据此决定预填什么
	CPUTarget       int32    `json:"cpu_target"`
	CurrentReplicas int32    `json:"current_replicas"`
	DesiredReplicas int32    `json:"desired_replicas"`
	Metrics         []string `json:"metrics"`    // 例如 cpu 45%/70%
	Conditions      []string `json:"conditions"` // AbleToScale / ScalingActive 的状态
	// Diagnosis 扩不上去的原因（人话）。模型回答「为什么没扩容」直接读它，
	// 不用自己去拼 conditions + 资源 requests。
	Diagnosis []string `json:"diagnosis"`
	Age       string   `json:"age"`
}

// ScaleResult 一次扩缩容的结果
type ScaleResult struct {
	Kind       string `json:"kind"`
	Name       string `json:"name"`
	Namespace  string `json:"namespace"`
	Previous   int32  `json:"previous"`
	Desired    int32  `json:"desired"`
	Applied    bool   `json:"applied"`
	DryRun     bool   `json:"dry_run"`
	HPAWarning string `json:"hpa_warning"` // 该工作负载被 HPA 管理时给出提示
	Message    string `json:"message"`
}

// ListHPAs 自动伸缩配置列表
func (s *K8SService) ListHPAs(clusterID uint, namespace string) ([]HPAItem, error) {
	cs, err := s.clientset(clusterID)
	if err != nil {
		return nil, err
	}
	list, err := cs.AutoscalingV2().HorizontalPodAutoscalers(namespace).List(context.Background(), metav1.ListOptions{})
	if err != nil {
		return nil, fmt.Errorf("获取 HPA 失败: %w", err)
	}
	now := time.Now()
	out := make([]HPAItem, 0, len(list.Items))
	for i := range list.Items {
		h := &list.Items[i]
		min := int32(1)
		if h.Spec.MinReplicas != nil {
			min = *h.Spec.MinReplicas
		}
		out = append(out, HPAItem{
			Name: h.Name, Namespace: h.Namespace,
			TargetKind: h.Spec.ScaleTargetRef.Kind, TargetName: h.Spec.ScaleTargetRef.Name,
			MinReplicas: min, MaxReplicas: h.Spec.MaxReplicas, CPUTarget: hpaCPUTarget(h),
			CurrentReplicas: h.Status.CurrentReplicas, DesiredReplicas: h.Status.DesiredReplicas,
			Metrics: hpaMetrics(h), Conditions: hpaConditions(h), Diagnosis: hpaDiagnosis(h, cs),
			Age: formatAge(now.Sub(h.CreationTimestamp.Time)),
		})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

// HPAUpdateRequest 是「调整自动伸缩」的入参。三个数值都可以只改一部分。
type HPAUpdateRequest struct {
	Namespace   string `json:"namespace"`
	MinReplicas *int32 `json:"min_replicas"`
	MaxReplicas *int32 `json:"max_replicas"`
	CPUTarget   *int32 `json:"cpu_target"`
	DryRun      bool   `json:"dry_run"`
}

type HPAUpdateResult struct {
	Name        string `json:"name"`
	Namespace   string `json:"namespace"`
	MinReplicas int32  `json:"min_replicas"`
	MaxReplicas int32  `json:"max_replicas"`
	CPUTarget   int32  `json:"cpu_target"`
	PrevMin     int32  `json:"prev_min"`
	PrevMax     int32  `json:"prev_max"`
	PrevCPU     int32  `json:"prev_cpu"`
	Applied     bool   `json:"applied"`
	Message     string `json:"message"`
}

// UpdateHPA 改 HPA 的 min/max 和 CPU 阈值。
//
// 只动这三个值：指标类型（CPU/内存/自定义）不在这里换——换成非 CPU 指标要重建
// metrics 结构，和「调个数」不是一回事，混在一起容易把别人配的 QPS 指标抹掉。
func (s *K8SService) UpdateHPA(clusterID uint, namespace, name string, req HPAUpdateRequest) (*HPAUpdateResult, error) {
	cs, err := s.clientset(clusterID)
	if err != nil {
		return nil, err
	}
	ctx := context.Background()
	h, err := cs.AutoscalingV2().HorizontalPodAutoscalers(namespace).Get(ctx, name, metav1.GetOptions{})
	if err != nil {
		return nil, fmt.Errorf("获取 HPA %s/%s 失败: %w", namespace, name, err)
	}

	res := &HPAUpdateResult{Name: h.Name, Namespace: h.Namespace, PrevMax: h.Spec.MaxReplicas}
	if h.Spec.MinReplicas != nil {
		res.PrevMin = *h.Spec.MinReplicas
	}
	res.PrevCPU = hpaCPUTarget(h)

	min := res.PrevMin
	max := res.PrevMax
	cpu := res.PrevCPU
	if req.MinReplicas != nil {
		min = *req.MinReplicas
	}
	if req.MaxReplicas != nil {
		max = *req.MaxReplicas
	}
	if req.CPUTarget != nil {
		cpu = *req.CPUTarget
	}
	if min < 0 {
		return nil, fmt.Errorf("最小副本不能小于 0（收到 %d）", min)
	}
	if max < 1 {
		return nil, fmt.Errorf("最大副本不能小于 1（收到 %d）", max)
	}
	if max > 500 {
		return nil, fmt.Errorf("最大副本不能超过 500（收到 %d）", max)
	}
	if min > max {
		return nil, fmt.Errorf("最小副本 %d 不能大于最大副本 %d", min, max)
	}
	if req.CPUTarget != nil && (cpu < 1 || cpu > 100) {
		return nil, fmt.Errorf("CPU 阈值要在 1–100 之间（收到 %d）", cpu)
	}

	if res.PrevMin == min && res.PrevMax == max && res.PrevCPU == cpu {
		res.MinReplicas, res.MaxReplicas, res.CPUTarget = min, max, cpu
		res.Message = "三个值都没变，无需调整"
		return res, nil
	}

	h.Spec.MinReplicas = &min
	h.Spec.MaxReplicas = max
	if req.CPUTarget != nil {
		setHPACPUMetric(h, cpu)
	}

	opts := metav1.UpdateOptions{}
	if req.DryRun {
		opts.DryRun = []string{metav1.DryRunAll}
	}
	if _, err := cs.AutoscalingV2().HorizontalPodAutoscalers(namespace).Update(ctx, h, opts); err != nil {
		return nil, fmt.Errorf("更新 HPA 失败: %w", err)
	}

	res.MinReplicas, res.MaxReplicas, res.CPUTarget = min, max, cpu
	res.Applied = !req.DryRun
	if req.DryRun {
		res.Message = fmt.Sprintf("校验通过：%d–%d 副本、CPU %d%%（集群侧 DryRun，未落盘）", min, max, cpu)
	} else {
		res.Message = fmt.Sprintf("已更新：副本 %d–%d（原 %d–%d）、CPU %d%%（原 %d%%）",
			min, max, res.PrevMin, res.PrevMax, cpu, res.PrevCPU)
	}
	return res, nil
}

// hpaCPUTarget 读现有 CPU 利用率阈值；没有 CPU 指标时返回 0。
func hpaCPUTarget(h *autoscalingv2.HorizontalPodAutoscaler) int32 {
	for i := range h.Spec.Metrics {
		m := h.Spec.Metrics[i]
		if m.Type == autoscalingv2.ResourceMetricSourceType && m.Resource != nil && m.Resource.Name == corev1.ResourceCPU {
			if m.Resource.Target.Type == autoscalingv2.UtilizationMetricType && m.Resource.Target.AverageUtilization != nil {
				return *m.Resource.Target.AverageUtilization
			}
		}
	}
	return 0
}

// setHPACPUMetric 改 CPU 阈值：已有 CPU 指标就地改，没有就追加一条。
func setHPACPUMetric(h *autoscalingv2.HorizontalPodAutoscaler, target int32) {
	util := autoscalingv2.UtilizationMetricType
	for i := range h.Spec.Metrics {
		m := &h.Spec.Metrics[i]
		if m.Type == autoscalingv2.ResourceMetricSourceType && m.Resource != nil && m.Resource.Name == corev1.ResourceCPU {
			m.Resource.Target = autoscalingv2.MetricTarget{Type: util, AverageUtilization: &target}
			return
		}
	}
	h.Spec.Metrics = append(h.Spec.Metrics, autoscalingv2.MetricSpec{
		Type: autoscalingv2.ResourceMetricSourceType,
		Resource: &autoscalingv2.ResourceMetricSource{
			Name:   corev1.ResourceCPU,
			Target: autoscalingv2.MetricTarget{Type: util, AverageUtilization: &target},
		},
	})
}

func hpaMetrics(h *autoscalingv2.HorizontalPodAutoscaler) []string {
	out := []string{}
	for _, m := range h.Spec.Metrics {
		if m.Resource != nil {
			target := ""
			if m.Resource.Target.AverageUtilization != nil {
				target = fmt.Sprintf("%d%%", *m.Resource.Target.AverageUtilization)
			} else if m.Resource.Target.AverageValue != nil {
				target = m.Resource.Target.AverageValue.String()
			}
			cur := ""
			for _, cm := range h.Status.CurrentMetrics {
				if cm.Resource != nil && cm.Resource.Name == m.Resource.Name {
					if cm.Resource.Current.AverageUtilization != nil {
						cur = fmt.Sprintf("%d%%", *cm.Resource.Current.AverageUtilization)
					} else if cm.Resource.Current.AverageValue != nil {
						cur = cm.Resource.Current.AverageValue.String()
					}
				}
			}
			if cur != "" {
				out = append(out, fmt.Sprintf("%s %s/%s", m.Resource.Name, cur, target))
			} else {
				out = append(out, fmt.Sprintf("%s ?/%s", m.Resource.Name, target))
			}
		}
	}
	return out
}

func hpaConditions(h *autoscalingv2.HorizontalPodAutoscaler) []string {
	out := []string{}
	for _, c := range h.Status.Conditions {
		if c.Status != "True" {
			out = append(out, fmt.Sprintf("%s: %s", c.Type, c.Message))
		}
	}
	return out
}

// ScaleWorkload 把 Deployment / StatefulSet 的副本数改到 replicas。
// dryRun 走服务端 DryRun：校验（配额、准入、字段）但不落盘。
func (s *K8SService) ScaleWorkload(clusterID uint, namespace, kind, name string, replicas int32, dryRun bool) (*ScaleResult, error) {
	cs, err := s.clientset(clusterID)
	if err != nil {
		return nil, err
	}
	if replicas < 0 || replicas > 500 {
		return nil, fmt.Errorf("副本数必须在 0–500 之间（收到 %d）", replicas)
	}
	ctx := context.Background()
	res := &ScaleResult{Kind: kind, Name: name, Namespace: namespace, Desired: replicas, DryRun: dryRun}

	// 被 HPA 管理时给出提示：手改副本数会被 HPA 覆盖回去
	if hs, err := cs.AutoscalingV2().HorizontalPodAutoscalers(namespace).List(ctx, metav1.ListOptions{}); err == nil {
		for i := range hs.Items {
			ref := hs.Items[i].Spec.ScaleTargetRef
			if strings.EqualFold(ref.Kind, kind) && ref.Name == name {
				res.HPAWarning = fmt.Sprintf("该工作负载由 HPA %s 管理（%d–%d 副本），手动改的副本数会被它覆盖回去",
					hs.Items[i].Name, derefInt32(hs.Items[i].Spec.MinReplicas), hs.Items[i].Spec.MaxReplicas)
			}
		}
	}

	opts := metav1.UpdateOptions{}
	if dryRun {
		opts.DryRun = []string{metav1.DryRunAll}
	}

	switch strings.ToLower(kind) {
	case "deployment", "deploy":
		w, err := cs.AppsV1().Deployments(namespace).Get(ctx, name, metav1.GetOptions{})
		if err != nil {
			return nil, fmt.Errorf("获取 Deployment %s 失败: %w", name, err)
		}
		res.Previous = derefInt32(w.Spec.Replicas)
		sc, err := cs.AppsV1().Deployments(namespace).GetScale(ctx, name, metav1.GetOptions{})
		if err != nil {
			return nil, fmt.Errorf("获取副本信息失败: %w", err)
		}
		sc.Spec.Replicas = replicas
		if _, err := cs.AppsV1().Deployments(namespace).UpdateScale(ctx, name, sc, opts); err != nil {
			return nil, fmt.Errorf("调整副本数失败: %w", err)
		}
		res.Kind = "Deployment"
	case "statefulset", "sts":
		w, err := cs.AppsV1().StatefulSets(namespace).Get(ctx, name, metav1.GetOptions{})
		if err != nil {
			return nil, fmt.Errorf("获取 StatefulSet %s 失败: %w", name, err)
		}
		res.Previous = derefInt32(w.Spec.Replicas)
		sc, err := cs.AppsV1().StatefulSets(namespace).GetScale(ctx, name, metav1.GetOptions{})
		if err != nil {
			return nil, fmt.Errorf("获取副本信息失败: %w", err)
		}
		sc.Spec.Replicas = replicas
		if _, err := cs.AppsV1().StatefulSets(namespace).UpdateScale(ctx, name, sc, opts); err != nil {
			return nil, fmt.Errorf("调整副本数失败: %w", err)
		}
		res.Kind = "StatefulSet"
	default:
		return nil, fmt.Errorf("暂不支持扩容 %s（只支持 Deployment / StatefulSet）", kind)
	}

	res.Applied = !dryRun
	if dryRun {
		res.Message = "校验通过（集群侧 DryRun，未落盘）"
	} else if replicas == 0 {
		res.Message = fmt.Sprintf("副本数 %d → 0：工作负载已停止服务（不是删除）", res.Previous)
	} else {
		res.Message = fmt.Sprintf("副本数 %d → %d", res.Previous, replicas)
	}
	return res, nil
}

// hpaDiagnosis 把「为什么扩不上去」翻译成人话。
// 常见三类：① 目标工作负载没设 requests，算不出利用率；
// ② ScalingActive 为 False（可能是 metrics 缺失/不可用）；③ 已经到最大副本数。
func hpaDiagnosis(h *autoscalingv2.HorizontalPodAutoscaler, cs kubernetes.Interface) []string {
	out := []string{}
	for _, c := range h.Status.Conditions {
		if c.Status == corev1.ConditionFalse && (c.Type == "ScalingActive" || c.Type == "AbleToScale") {
			out = append(out, fmt.Sprintf("%s=false：%s", c.Type, c.Message))
		}
	}
	// 指标读不到（status 里没有 currentMetrics）也算一种原因
	if len(h.Status.CurrentMetrics) == 0 {
		out = append(out, "读不到当前指标：metrics-server 未就绪，或目标 Pod 没有可用采样")
	}
	// 目标工作负载缺 requests：HPA 按「利用率」扩容时算不出百分比
	if h.Spec.ScaleTargetRef.Kind == "Deployment" {
		if d, err := cs.AppsV1().Deployments(h.Namespace).Get(context.Background(), h.Spec.ScaleTargetRef.Name, metav1.GetOptions{}); err == nil {
			var missing []string
			for _, c := range d.Spec.Template.Spec.Containers {
				if _, ok := c.Resources.Requests[corev1.ResourceCPU]; !ok {
					missing = append(missing, c.Name+"(cpu)")
				}
			}
			if len(missing) > 0 {
				out = append(out, fmt.Sprintf("目标工作负载没有设置 CPU request（%s），按利用率扩容算不出来——补上 requests 才能扩", strings.Join(missing, ", ")))
			}
		}
	}
	if h.Status.DesiredReplicas >= h.Spec.MaxReplicas && h.Spec.MaxReplicas > 0 {
		out = append(out, fmt.Sprintf("已达到最大副本数 %d，要再扩得先调高 maxReplicas", h.Spec.MaxReplicas))
	}
	if len(out) == 0 {
		out = append(out, "无异常：指标正常，未触发扩容阈值")
	}
	return out
}
