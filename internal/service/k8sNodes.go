package service

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"time"

	corev1 "k8s.io/api/core/v1"

	"github.com/ZebraOps/zebra-cicd/internal/core"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// NodeSummary 集群节点视图
type NodeSummary struct {
	Name          string   `json:"name"`
	Status        string   `json:"status"` // Ready / NotReady / Unknown
	Roles         []string `json:"roles"`
	Version       string   `json:"version"`
	InternalIP    string   `json:"internal_ip"`
	CPUCapacity   int64    `json:"cpu_capacity_milli"`
	MemCapacity   int64    `json:"mem_capacity_bytes"`
	CPUAllocated  int64    `json:"cpu_allocated_milli"`
	MemAllocated  int64    `json:"mem_allocated_bytes"`
	PodCount      int      `json:"pod_count"`
	PodCapacity   int64    `json:"pod_capacity"`
	CPUUsageMilli *int64   `json:"cpu_usage_milli"`
	MemUsageBytes *int64   `json:"mem_usage_bytes"`
	Age           string   `json:"age"`
	Unschedulable bool     `json:"unschedulable"`
	Taints        string   `json:"taints,omitempty"`
}

// ListNodes 列出集群节点：状态、容量、已分配、Pod 数、指标。
// 「已分配」来自 Pod requests 求和，「使用」来自 metrics.k8s.io（采集不到为 nil，不是 0）。
func (s *K8SService) ListNodes(clusterID uint) ([]NodeSummary, error) {
	cluster, err := s.clusterRepo.GetByID(clusterID)
	if err != nil {
		return nil, err
	}
	clientset, err := s.createK8sClient(cluster)
	if err != nil {
		return nil, err
	}
	ctx := context.Background()

	nodes, err := clientset.CoreV1().Nodes().List(ctx, metav1.ListOptions{})
	if err != nil {
		return nil, fmt.Errorf("获取节点列表失败: %w", err)
	}
	pods, err := clientset.CoreV1().Pods("").List(ctx, metav1.ListOptions{})
	if err != nil {
		return nil, fmt.Errorf("获取 Pod 列表失败: %w", err)
	}

	// 每个节点：Pod 数 + requests 求和
	podCount := map[string]int{}
	cpuReq := map[string]int64{}
	memReq := map[string]int64{}
	for i := range pods.Items {
		p := &pods.Items[i]
		node := p.Spec.NodeName
		if node == "" {
			continue
		}
		podCount[node]++
		for _, c := range p.Spec.Containers {
			if c.Resources.Requests != nil {
				cpuReq[node] += c.Resources.Requests.Cpu().MilliValue()
				memReq[node] += c.Resources.Requests.Memory().Value()
			}
		}
	}

	// 指标（可能没装 metrics-server，失败就当没有）
	usage := s.nodeUsageMap(clusterID)

	now := time.Now()
	out := make([]NodeSummary, 0, len(nodes.Items))
	for i := range nodes.Items {
		n := &nodes.Items[i]
		item := NodeSummary{
			Name:          n.Name,
			Status:        nodeStatus(n),
			Roles:         nodeRoles(n),
			Version:       n.Status.NodeInfo.KubeletVersion,
			CPUCapacity:   n.Status.Capacity.Cpu().MilliValue(),
			MemCapacity:   n.Status.Capacity.Memory().Value(),
			CPUAllocated:  cpuReq[n.Name],
			MemAllocated:  memReq[n.Name],
			PodCount:      podCount[n.Name],
			PodCapacity:   n.Status.Capacity.Pods().Value(),
			Age:           formatAge(now.Sub(n.CreationTimestamp.Time)),
			Unschedulable: n.Spec.Unschedulable,
			InternalIP:    nodeInternalIP(n),
			Taints:        nodeTaints(n),
		}
		if u, ok := usage[n.Name]; ok {
			cpu, mem := u[0], u[1]
			item.CPUUsageMilli = &cpu
			item.MemUsageBytes = &mem
		}
		out = append(out, item)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

func nodeStatus(n *corev1.Node) string {
	for _, c := range n.Status.Conditions {
		if c.Type != corev1.NodeReady {
			continue
		}
		switch c.Status {
		case corev1.ConditionTrue:
			return "Ready"
		case corev1.ConditionFalse:
			return "NotReady"
		default:
			return "Unknown"
		}
	}
	return "Unknown"
}

func nodeRoles(n *corev1.Node) []string {
	var roles []string
	for k := range n.Labels {
		if k == "node-role.kubernetes.io/master" || k == "node-role.kubernetes.io/control-plane" {
			roles = append(roles, "control-plane")
		}
	}
	sort.Strings(roles)
	if len(roles) == 0 {
		return []string{"worker"}
	}
	return roles
}

func nodeInternalIP(n *corev1.Node) string {
	for _, a := range n.Status.Addresses {
		if a.Type == corev1.NodeInternalIP {
			return a.Address
		}
	}
	return ""
}

func nodeTaints(n *corev1.Node) string {
	if len(n.Spec.Taints) == 0 {
		return ""
	}
	s := ""
	for i, t := range n.Spec.Taints {
		if i > 0 {
			s += ", "
		}
		s += string(t.Key)
		if t.Value != "" {
			s += "=" + t.Value
		}
		s += ":" + string(t.Effect)
	}
	return s
}

// ClusterEvent 集群事件（不限于单个 Pod）
type ClusterEvent struct {
	Type      string `json:"type"` // Normal / Warning
	Reason    string `json:"reason"`
	Message   string `json:"message"`
	Object    string `json:"object"` // Kind/Name
	Namespace string `json:"namespace"`
	Count     int32  `json:"count"`
	LastSeen  string `json:"last_seen"`
	Age       string `json:"age"`
}

// ListEvents 集群事件中心。namespace 为空表示全部命名空间；
// workload 非空时只保留 involvedObject.name 以它开头的（Deployment 的事件多挂在 ReplicaSet/Pod 上）。
func (s *K8SService) ListEvents(clusterID uint, namespace, workload, evType string, limit int) ([]ClusterEvent, error) {
	cluster, err := s.clusterRepo.GetByID(clusterID)
	if err != nil {
		return nil, err
	}
	clientset, err := s.createK8sClient(cluster)
	if err != nil {
		return nil, err
	}
	if limit <= 0 || limit > 500 {
		limit = 200
	}
	list, err := clientset.CoreV1().Events(namespace).List(context.Background(), metav1.ListOptions{})
	if err != nil {
		return nil, fmt.Errorf("获取事件失败: %w", err)
	}

	now := time.Now()
	out := make([]ClusterEvent, 0, len(list.Items))
	for i := range list.Items {
		e := &list.Items[i]
		if evType != "" && e.Type != evType {
			continue
		}
		if workload != "" && !hasPrefix(e.InvolvedObject.Name, workload+"-") && e.InvolvedObject.Name != workload {
			continue
		}
		ts := e.LastTimestamp.Time
		if ts.IsZero() {
			ts = e.EventTime.Time
		}
		out = append(out, ClusterEvent{
			Type:      e.Type,
			Reason:    e.Reason,
			Message:   e.Message,
			Object:    e.InvolvedObject.Kind + "/" + e.InvolvedObject.Name,
			Namespace: e.Namespace,
			Count:     e.Count,
			LastSeen:  ts.Format("01-02 15:04:05"),
			Age:       formatAge(now.Sub(ts)),
		})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].LastSeen > out[j].LastSeen })
	if len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}

func hasPrefix(s, prefix string) bool {
	return len(s) >= len(prefix) && s[:len(prefix)] == prefix
}

// nodeUsageMap 读 metrics.k8s.io 的节点用量；失败返回空 map（前端显示「未采集」）
// metrics.k8s.io 不在 typed client 里，和其它指标一样直接打 API Server
func (s *K8SService) nodeUsageMap(clusterID uint) map[string][2]int64 {
	out := map[string][2]int64{}
	cluster, err := s.clusterRepo.GetByID(clusterID)
	if err != nil {
		return out
	}
	cfg, err := core.NewRestConfigFromClusterConfig(cluster.ApiServer, cluster.CaCert,
		cluster.ClientCert, cluster.ClientKey, cluster.Token, cluster.SkipVerify)
	if err != nil {
		return out
	}
	cfg.Timeout = 5 * time.Second
	body, err := restGET(cfg, "/apis/metrics.k8s.io/v1beta1/nodes")
	if err != nil {
		return out
	}
	var list struct {
		Items []struct {
			Metadata struct {
				Name string `json:"name"`
			} `json:"metadata"`
			Usage struct {
				CPU    string `json:"cpu"`
				Memory string `json:"memory"`
			} `json:"usage"`
		} `json:"items"`
	}
	if json.Unmarshal(body, &list) != nil {
		return out
	}
	for _, it := range list.Items {
		out[it.Metadata.Name] = [2]int64{parseCPUQuantity(it.Usage.CPU), parseMemQuantity(it.Usage.Memory)}
	}
	return out
}

// formatAge 把时长压成 k8s 风格的 3d4h / 15h / 42m
func formatAge(d time.Duration) string {
	if d < time.Minute {
		return fmt.Sprintf("%ds", int(d.Seconds()))
	}
	days := int(d.Hours()) / 24
	hours := int(d.Hours()) % 24
	mins := int(d.Minutes()) % 60
	if days > 0 {
		return fmt.Sprintf("%dd%dh", days, hours)
	}
	if hours > 0 {
		return fmt.Sprintf("%dh%dm", hours, mins)
	}
	return fmt.Sprintf("%dm", mins)
}
