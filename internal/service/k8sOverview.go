package service

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"time"

	"github.com/ZebraOps/ZebraCICD/internal/core"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/rest"
)

// ClusterOverview 集群详情页的仪表盘数据（一次请求拿全，避免前端并发打 6 个接口）
type ClusterOverview struct {
	ClusterID  uint   `json:"cluster_id"`
	Name       string `json:"name"`
	Version    string `json:"version"`
	Status     string `json:"status"` // Healthy / Degraded / Unreachable
	Namespaces int    `json:"namespaces"`

	Nodes OverviewNodes `json:"nodes"`
	Pods  OverviewPods  `json:"pods"`
	// PodsByNamespace 按命名空间的 Pod 分布（按总数降序），
	// 让「哪个命名空间 Pod 最多」这类问题一次就能回答，不用模型逐个命名空间去枚举
	PodsByNamespace []NamespacePodCount `json:"pods_by_namespace"`
	Load            OverviewLoad        `json:"load"`

	Workloads OverviewWorkloads `json:"workloads"`
	HPAs      int               `json:"hpas"`
	CronJobs  int               `json:"cronjobs"`
	PVCs      int               `json:"pvcs"`

	RecentEvents []OverviewEvent `json:"recent_events"`
	CollectedAt  string          `json:"collected_at"`
}

// NamespacePodCount 某个命名空间的 Pod 统计
type NamespacePodCount struct {
	Namespace string `json:"namespace"`
	Total     int    `json:"total"`
	Running   int    `json:"running"`
}

type OverviewNodes struct {
	Total         int     `json:"total"`
	Ready         int     `json:"ready"`
	Unschedulable int     `json:"unschedulable"`
	CPUCapacity   int64   `json:"cpu_capacity_milli"`
	CPURequested  int64   `json:"cpu_requested_milli"`
	CPUPercent    float64 `json:"cpu_percent"` // 已分配（requests 之和）/ 可分配
	MemCapacity   int64   `json:"mem_capacity_bytes"`
	MemRequested  int64   `json:"mem_requested_bytes"`
	MemPercent    float64 `json:"mem_percent"`
}

type OverviewPods struct {
	Total     int `json:"total"`
	Running   int `json:"running"`
	Pending   int `json:"pending"`
	Failed    int `json:"failed"`
	Succeeded int `json:"succeeded"`
}

// OverviewLoad 是实际用量（来自 metrics-server），和 requests 是两回事
type OverviewLoad struct {
	Available   bool    `json:"available"`
	CPUUsed     int64   `json:"cpu_used_milli"`
	CPUPercent  float64 `json:"cpu_percent"`
	MemUsed     int64   `json:"mem_used_bytes"`
	MemPercent  float64 `json:"mem_percent"`
	MeasuredAt  string  `json:"measured_at"`
	Unavailable string  `json:"unavailable_reason"`
}

type OverviewWorkloads struct {
	Total    int `json:"total"`
	Healthy  int `json:"healthy"`
	Degraded int `json:"degraded"`
	Down     int `json:"down"`
}

type OverviewEvent struct {
	Type      string `json:"type"`
	Reason    string `json:"reason"`
	Object    string `json:"object"`
	Namespace string `json:"namespace"`
	Message   string `json:"message"`
	Count     int32  `json:"count"`
	LastSeen  string `json:"last_seen"`
}

// GetClusterOverview 汇总详情页需要的全部指标。
// 单个子查询失败不影响整体：能拿到什么返回什么，拿不到的字段留空并标 Unavailable。
func (s *K8SService) GetClusterOverview(clusterID uint) (*ClusterOverview, error) {
	cluster, err := s.clusterRepo.GetByID(clusterID)
	if err != nil {
		return nil, err
	}
	cs, err := s.createK8sClient(cluster)
	if err != nil {
		// 连不上集群：返回一个「不可达」的概览，而不是整个详情页 500
		return &ClusterOverview{
			ClusterID: cluster.ID, Name: cluster.Name, Status: "Unreachable",
			Load:         OverviewLoad{Available: false, Unavailable: err.Error()},
			RecentEvents: []OverviewEvent{},
			CollectedAt:  time.Now().Format("2006-01-02 15:04:05"),
		}, nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	out := &ClusterOverview{ClusterID: cluster.ID, Name: cluster.Name, Status: "Healthy", RecentEvents: []OverviewEvent{}}

	// 版本
	if v, err := cs.Discovery().ServerVersion(); err == nil {
		out.Version = v.GitVersion
	}

	// 节点：容量 + 已分配（sum of pod requests）
	if nodes, err := cs.CoreV1().Nodes().List(ctx, metav1.ListOptions{}); err != nil {
		// 连得上 API 但读不到节点（凭据失效 / 网络半通 / 超时）：
		// 之前这里被 err == nil 吞掉，结果「不可达」被显示成 Healthy 或 Empty，多集群摘要会误判。
		out.Status = "Unreachable"
		out.Load = OverviewLoad{Available: false, Unavailable: err.Error()}
		out.CollectedAt = time.Now().Format("2006-01-02 15:04:05")
		return out, nil
	} else {
		out.Nodes.Total = len(nodes.Items)
		for i := range nodes.Items {
			n := &nodes.Items[i]
			ready := false
			for _, c := range n.Status.Conditions {
				if c.Type == corev1.NodeReady && c.Status == corev1.ConditionTrue {
					ready = true
				}
			}
			if ready {
				out.Nodes.Ready++
			}
			if n.Spec.Unschedulable {
				out.Nodes.Unschedulable++
			}
			if q, ok := n.Status.Allocatable[corev1.ResourceCPU]; ok {
				out.Nodes.CPUCapacity += q.MilliValue()
			}
			if q, ok := n.Status.Allocatable[corev1.ResourceMemory]; ok {
				out.Nodes.MemCapacity += q.Value()
			}
		}
	}

	nsCount := map[string]*NamespacePodCount{}
	// Pod：状态分布 + 请求量
	if pods, err := cs.CoreV1().Pods("").List(ctx, metav1.ListOptions{}); err == nil {
		out.Pods.Total = len(pods.Items)

		for i := range pods.Items {
			p := &pods.Items[i]
			switch p.Status.Phase {
			case corev1.PodRunning:
				out.Pods.Running++
			case corev1.PodPending:
				out.Pods.Pending++
			case corev1.PodFailed:
				out.Pods.Failed++
			case corev1.PodSucceeded:
				out.Pods.Succeeded++
			}
			if _, ok := nsCount[p.Namespace]; !ok {
				nsCount[p.Namespace] = &NamespacePodCount{Namespace: p.Namespace}
			}
			nsCount[p.Namespace].Total++
			if p.Status.Phase == corev1.PodRunning {
				nsCount[p.Namespace].Running++
			}
			for _, c := range p.Spec.Containers {
				if q, ok := c.Resources.Requests[corev1.ResourceCPU]; ok {
					out.Nodes.CPURequested += q.MilliValue()
				}
				if q, ok := c.Resources.Requests[corev1.ResourceMemory]; ok {
					out.Nodes.MemRequested += q.Value()
				}
			}
		}
	}
	// 把 map 摊平成按总数降序的切片：模型/前端都直接读顺序，不用自己排
	for _, c := range nsCount {
		out.PodsByNamespace = append(out.PodsByNamespace, *c)
	}
	sort.Slice(out.PodsByNamespace, func(i, j int) bool { return out.PodsByNamespace[i].Total > out.PodsByNamespace[j].Total })
	if out.Nodes.CPUCapacity > 0 {
		out.Nodes.CPUPercent = round1(float64(out.Nodes.CPURequested) / float64(out.Nodes.CPUCapacity) * 100)
	}
	if out.Nodes.MemCapacity > 0 {
		out.Nodes.MemPercent = round1(float64(out.Nodes.MemRequested) / float64(out.Nodes.MemCapacity) * 100)
	}

	// 命名空间 / HPA / CronJob / PVC 计数
	if ns, err := cs.CoreV1().Namespaces().List(ctx, metav1.ListOptions{}); err == nil {
		out.Namespaces = len(ns.Items)
	}
	if hs, err := cs.AutoscalingV2().HorizontalPodAutoscalers("").List(ctx, metav1.ListOptions{}); err == nil {
		out.HPAs = len(hs.Items)
	}
	if cj, err := cs.BatchV1().CronJobs("").List(ctx, metav1.ListOptions{}); err == nil {
		out.CronJobs = len(cj.Items)
	}
	if pvc, err := cs.CoreV1().PersistentVolumeClaims("").List(ctx, metav1.ListOptions{}); err == nil {
		out.PVCs = len(pvc.Items)
	}

	// 工作负载健康分布
	out.Workloads = s.overviewWorkloads(clusterID)

	// 最近告警事件（只取 Warning，取不到就当空）
	if evs, err := cs.CoreV1().Events("").List(ctx, metav1.ListOptions{}); err == nil {
		warn := make([]corev1.Event, 0, len(evs.Items))
		for i := range evs.Items {
			if evs.Items[i].Type == corev1.EventTypeWarning {
				warn = append(warn, evs.Items[i])
			}
		}
		sort.Slice(warn, func(i, j int) bool {
			return warn[i].LastTimestamp.Time.After(warn[j].LastTimestamp.Time)
		})
		if len(warn) > 8 {
			warn = warn[:8]
		}
		for i := range warn {
			e := &warn[i]
			obj := fmt.Sprintf("%s/%s", e.InvolvedObject.Kind, e.InvolvedObject.Name)
			out.RecentEvents = append(out.RecentEvents, OverviewEvent{
				Type: e.Type, Reason: e.Reason, Object: obj, Namespace: e.Namespace,
				Message: e.Message, Count: e.Count,
				LastSeen: e.LastTimestamp.Format("01-02 15:04"),
			})
		}
	}

	if out.Nodes.Ready < out.Nodes.Total || out.Pods.Failed > 0 {
		out.Status = "Degraded"
	}
	// 0 个节点不是「健康」：要么凭据失效、要么连的是空集群。
	// 之前这里显示 Healthy，导致多集群摘要里两个空集群看起来都正常，容易误判。
	if out.Nodes.Total == 0 {
		out.Status = "Empty"
	}

	// 实际用量（metrics-server）；没有就标记不可用，绝不显示 0
	if load, err := s.overviewLoad(clusterID, out.Nodes); err == nil {
		out.Load = *load
	} else {
		out.Load = OverviewLoad{Available: false, Unavailable: err.Error()}
	}

	out.CollectedAt = time.Now().Format("2006-01-02 15:04:05")
	return out, nil
}

func round1(f float64) float64 {
	return float64(int(f*10+0.5)) / 10
}

// overviewWorkloads 统计 Deployment / StatefulSet / DaemonSet 的健康分布
func (s *K8SService) overviewWorkloads(clusterID uint) OverviewWorkloads {
	out := OverviewWorkloads{}
	cfg, err := s.overviewCfg(clusterID)
	if err != nil {
		return out
	}
	type item struct {
		Spec struct {
			Replicas *int32 `json:"replicas"`
		} `json:"spec"`
		Status struct {
			Ready   int32 `json:"readyReplicas"`
			Number  int32 `json:"numberReady"`
			Desired int32 `json:"desiredNumberScheduled"`
		} `json:"status"`
	}
	count := func(path string, isDaemonSet bool) (total, healthy, down int) {
		body, err := restGET(cfg, path)
		if err != nil {
			return 0, 0, 0
		}
		var list struct {
			Items []item `json:"items"`
		}
		if err := json.Unmarshal(body, &list); err != nil {
			return 0, 0, 0
		}
		for _, it := range list.Items {
			desired, ready := int32(1), it.Status.Ready
			if isDaemonSet {
				desired, ready = it.Status.Desired, it.Status.Number
			} else if it.Spec.Replicas != nil {
				desired = *it.Spec.Replicas
			}
			if desired == 0 {
				continue // 有意缩到 0 的不算异常
			}
			total++
			switch {
			case ready >= desired:
				healthy++
			case ready == 0:
				down++
			}
		}
		return total, healthy, down
	}
	for _, p := range []struct {
		path   string
		daemon bool
	}{
		{"/apis/apps/v1/deployments", false},
		{"/apis/apps/v1/statefulsets", false},
		{"/apis/apps/v1/daemonsets", true},
	} {
		t, h, d := count(p.path, p.daemon)
		out.Total += t
		out.Healthy += h
		out.Down += d
	}
	out.Degraded = out.Total - out.Healthy - out.Down
	return out
}

// overviewLoad 读 metrics.k8s.io 的节点实际用量。
// 拿不到就返回错误，由调用方标记「未采集」——绝不能把不可用写成 0%。
func (s *K8SService) overviewLoad(clusterID uint, capacity OverviewNodes) (*OverviewLoad, error) {
	cfg, err := s.overviewCfg(clusterID)
	if err != nil {
		return nil, fmt.Errorf("集群连接配置不可用：%v", err)
	}
	body, err := restGET(cfg, "/apis/metrics.k8s.io/v1beta1/nodes")
	if err != nil {
		return nil, fmt.Errorf("metrics-server 不可用：%v", err)
	}
	var list struct {
		Items []struct {
			Usage struct {
				CPU    string `json:"cpu"`
				Memory string `json:"memory"`
			} `json:"usage"`
		} `json:"items"`
	}
	if err := json.Unmarshal(body, &list); err != nil {
		return nil, fmt.Errorf("解析 metrics 失败：%v", err)
	}
	res := &OverviewLoad{Available: true, MeasuredAt: time.Now().Format("2006-01-02 15:04:05")}
	for _, it := range list.Items {
		if q, err := resource.ParseQuantity(it.Usage.CPU); err == nil {
			res.CPUUsed += q.MilliValue()
		}
		if q, err := resource.ParseQuantity(it.Usage.Memory); err == nil {
			res.MemUsed += q.Value()
		}
	}
	if capacity.CPUCapacity > 0 {
		res.CPUPercent = round1(float64(res.CPUUsed) / float64(capacity.CPUCapacity) * 100)
	}
	if capacity.MemCapacity > 0 {
		res.MemPercent = round1(float64(res.MemUsed) / float64(capacity.MemCapacity) * 100)
	}
	return res, nil
}

func (s *K8SService) overviewCfg(clusterID uint) (*rest.Config, error) {
	cluster, err := s.clusterRepo.GetByID(clusterID)
	if err != nil {
		return nil, err
	}
	cfg, err := core.NewRestConfigFromClusterConfig(cluster.ApiServer, cluster.CaCert,
		cluster.ClientCert, cluster.ClientKey, cluster.Token, cluster.SkipVerify)
	if err != nil {
		return nil, err
	}
	cfg.Timeout = 5 * time.Second
	return cfg, nil
}

// ClusterHealth 多集群健康摘要：一行一个集群，问「哪个集群有问题」直接读它，
// 不用逐个集群拉 overview 再自己比。
type ClusterHealth struct {
	ID          uint   `json:"id"`
	Name        string `json:"name"`
	Vendor      string `json:"vendor"`            // 云厂商（kind / 阿里云 / 自建…）
	Environment string `json:"environment"`       // 所属环境（Test / Prod…）
	Version     string `json:"version,omitempty"` // 连上时才有 k8s 版本
	Status      string `json:"status"`            // Healthy / Degraded / Empty / Unreachable
	Reachable   bool   `json:"reachable"`         // 连不上时 false，其余字段为 0
	Error       string `json:"error,omitempty"`

	NodesReady        int `json:"nodes_ready"`
	NodesTotal        int `json:"nodes_total"`
	PodsRunning       int `json:"pods_running"`
	PodsTotal         int `json:"pods_total"`
	WorkloadsDegraded int `json:"workloads_degraded"`
	WorkloadsDown     int `json:"workloads_down"`

	CPUAllocPercent float64 `json:"cpu_alloc_percent"` // 已分配 / 可分配
	MemAllocPercent float64 `json:"mem_alloc_percent"`
}

// ListClusterHealth 汇总所有已登记集群的健康状况。
// 单个集群连不上不影响其它集群（错误只记在该行）。
func (s *K8SService) ListClusterHealth() ([]ClusterHealth, error) {
	clusters, err := s.clusterRepo.List()
	if err != nil {
		return nil, err
	}
	out := make([]ClusterHealth, 0, len(clusters))
	for i := range clusters {
		c := &clusters[i]
		h := ClusterHealth{ID: c.ID, Name: c.Name, Vendor: c.Vendor, Environment: c.Environment, Status: "Unreachable"}
		ov, err := s.GetClusterOverview(c.ID)
		if err != nil {
			h.Error = err.Error()
			out = append(out, h)
			continue
		}
		h.Status = ov.Status
		h.Version = ov.Version
		h.Reachable = ov.Status != "Unreachable"
		if !h.Reachable {
			h.Error = ov.Load.Unavailable
		}
		h.NodesReady, h.NodesTotal = ov.Nodes.Ready, ov.Nodes.Total
		h.PodsRunning, h.PodsTotal = ov.Pods.Running, ov.Pods.Total
		h.WorkloadsDegraded, h.WorkloadsDown = ov.Workloads.Degraded, ov.Workloads.Down
		h.CPUAllocPercent, h.MemAllocPercent = ov.Nodes.CPUPercent, ov.Nodes.MemPercent
		out = append(out, h)
	}
	return out, nil
}
