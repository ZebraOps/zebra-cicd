package service

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"time"

	autoscalingv2 "k8s.io/api/autoscaling/v2"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// HPAItem 自动伸缩配置
type HPAItem struct {
	Name            string   `json:"name"`
	Namespace       string   `json:"namespace"`
	TargetKind      string   `json:"target_kind"`
	TargetName      string   `json:"target_name"`
	MinReplicas     int32    `json:"min_replicas"`
	MaxReplicas     int32    `json:"max_replicas"`
	CurrentReplicas int32    `json:"current_replicas"`
	DesiredReplicas int32    `json:"desired_replicas"`
	Metrics         []string `json:"metrics"`    // 例如 cpu 45%/70%
	Conditions      []string `json:"conditions"` // AbleToScale / ScalingActive 的状态
	Age             string   `json:"age"`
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
			MinReplicas: min, MaxReplicas: h.Spec.MaxReplicas,
			CurrentReplicas: h.Status.CurrentReplicas, DesiredReplicas: h.Status.DesiredReplicas,
			Metrics: hpaMetrics(h), Conditions: hpaConditions(h),
			Age: formatAge(now.Sub(h.CreationTimestamp.Time)),
		})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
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
