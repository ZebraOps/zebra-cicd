package service

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/ZebraOps/zebra-cicd/internal/core"
	autoscalingv2 "k8s.io/api/autoscaling/v2"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/rest"
)

// 工作负载视角（P0）
//
// 集群页原来只有一个 Pod 列表，看不出「这个服务到底好不好」。
// 这里按 Deployment/StatefulSet/DaemonSet 汇总，把副本、异常、资源用量放一行，
// 第一屏就能判断该点进哪个服务。

// WorkloadSummary 一个工作负载的状态摘要
type WorkloadSummary struct {
	Name       string   `json:"name"`
	Kind       string   `json:"kind"`
	Namespace  string   `json:"namespace"`
	Ready      int32    `json:"ready"`
	Desired    int32    `json:"desired"`
	Available  int32    `json:"available"`
	Updated    int32    `json:"updated"`
	Images     []string `json:"images"`
	Status     string   `json:"status"`
	Issues     []string `json:"issues"`
	AgeSeconds int64    `json:"age_seconds"`
	Restarts   int32    `json:"restarts"` // 该工作负载所有 Pod 的重启次数之和（排「谁在反复崩」用）

	// 指标：没有 metrics-server 时保持 nil，前端显示「未采集」而不是 0
	CPUMilli      *int64   `json:"cpu_milli,omitempty"`
	MemBytes      *int64   `json:"mem_bytes,omitempty"`
	CPULimitMilli *int64   `json:"cpu_limit_milli,omitempty"`
	MemLimitBytes *int64   `json:"mem_limit_bytes,omitempty"`
	CPUPercent    *float64 `json:"cpu_percent,omitempty"`
	MemPercent    *float64 `json:"mem_percent,omitempty"`

	// 谁在管它的副本数：被 HPA 接管时手动改副本一定会被拉回区间内，
	// 列表里就得能看出来，别让人改完再问「为什么又变回去了」。
	HPAName string `json:"hpa_name,omitempty"`
	HPAMin  int32  `json:"hpa_min,omitempty"`
	HPAMax  int32  `json:"hpa_max,omitempty"`
}

// PodDetail Pod 粒度信息（比 types.PodInfo 多了重启次数、退出码、容器列表）
type PodDetail struct {
	Name       string            `json:"name"`
	Namespace  string            `json:"namespace"`
	Status     string            `json:"status"`
	NodeName   string            `json:"node_name"`
	PodIP      string            `json:"pod_ip"`
	Restarts   int32             `json:"restarts"`
	Ready      bool              `json:"ready"`
	StartTime  *time.Time        `json:"start_time,omitempty"`
	Containers []ContainerDetail `json:"containers"`
	CPUMilli   *int64            `json:"cpu_milli,omitempty"`
	MemBytes   *int64            `json:"mem_bytes,omitempty"`
	AgeSeconds int64             `json:"age_seconds"`
	CreatedAt  string            `json:"created_at"`
	// ImageTag / ImageDigest 来自部署时写入的注解（zebraops.io/image-tag、zebraops.io/image-digest）：
	// 看版本用 tag，核对「声明态=运行态」用 digest
	ImageTag    string `json:"image_tag"`
	ImageDigest string `json:"image_digest"`
}

// ContainerDetail 容器状态
type ContainerDetail struct {
	Name         string `json:"name"`
	Image        string `json:"image"`      // 运行中的镜像（status，可能带旧 tag）
	SpecImage    string `json:"spec_image"` // Pod 声明的镜像（spec.template 下发的那一个）
	ImageID      string `json:"image_id"`   // 运行中镜像的 digest（repo@sha256:...），用于判断「声明=运行」
	Ready        bool   `json:"ready"`
	Restarts     int32  `json:"restarts"`
	State        string `json:"state"`  // running / waiting / terminated
	Reason       string `json:"reason"` // CrashLoopBackOff / ImagePullBackOff …
	LastExitCode *int32 `json:"last_exit_code,omitempty"`
	LastReason   string `json:"last_reason,omitempty"`
}

type podUsage struct {
	cpuMilli int64
	memBytes int64
	restarts int32
}

// ListWorkloads 汇总某命名空间（namespace 为空表示全部）的工作负载
func (s *K8SService) ListWorkloads(clusterID uint, namespace string) ([]WorkloadSummary, error) {
	cluster, err := s.clusterRepo.GetByID(clusterID)
	if err != nil {
		return nil, err
	}
	clientset, err := s.createK8sClient(cluster)
	if err != nil {
		return nil, err
	}
	ctx := context.Background()
	usage := s.podUsageMap(clusterID, namespace)
	restarts := s.podRestartMap(clusterID, namespace)
	for name, n := range restarts { // 把重启数并进用量表，后面按工作负载前缀汇总
		u := usage[name]
		u.restarts = n
		usage[name] = u
	}
	now := time.Now()

	var out []WorkloadSummary

	deps, err := clientset.AppsV1().Deployments(namespace).List(ctx, metav1.ListOptions{})
	if err != nil {
		return nil, err
	}
	for _, d := range deps.Items {
		containers := d.Spec.Template.Spec.Containers
		w := WorkloadSummary{
			Name: d.Name, Kind: "Deployment", Namespace: d.Namespace,
			Desired:       derefInt32(d.Spec.Replicas),
			Ready:         d.Status.ReadyReplicas,
			Available:     d.Status.AvailableReplicas,
			Updated:       d.Status.UpdatedReplicas,
			AgeSeconds:    int64(now.Sub(d.CreationTimestamp.Time).Seconds()),
			Images:        containerImages(containers),
			CPULimitMilli: containersCPULimit(containers),
			MemLimitBytes: containersMemLimit(containers),
		}
		w.Status, w.Issues = workloadHealth(w)
		out = append(out, w)
	}

	sts, err := clientset.AppsV1().StatefulSets(namespace).List(ctx, metav1.ListOptions{})
	if err != nil {
		return nil, err
	}
	for _, d := range sts.Items {
		containers := d.Spec.Template.Spec.Containers
		w := WorkloadSummary{
			Name: d.Name, Kind: "StatefulSet", Namespace: d.Namespace,
			Desired:       derefInt32(d.Spec.Replicas),
			Ready:         d.Status.ReadyReplicas,
			Available:     d.Status.CurrentReplicas,
			Updated:       d.Status.UpdatedReplicas,
			AgeSeconds:    int64(now.Sub(d.CreationTimestamp.Time).Seconds()),
			Images:        containerImages(containers),
			CPULimitMilli: containersCPULimit(containers),
			MemLimitBytes: containersMemLimit(containers),
		}
		w.Status, w.Issues = workloadHealth(w)
		out = append(out, w)
	}

	ds, err := clientset.AppsV1().DaemonSets(namespace).List(ctx, metav1.ListOptions{})
	if err != nil {
		return nil, err
	}
	for _, d := range ds.Items {
		containers := d.Spec.Template.Spec.Containers
		w := WorkloadSummary{
			Name: d.Name, Kind: "DaemonSet", Namespace: d.Namespace,
			Desired:       d.Status.DesiredNumberScheduled,
			Ready:         d.Status.NumberReady,
			Available:     d.Status.NumberAvailable,
			Updated:       d.Status.UpdatedNumberScheduled,
			AgeSeconds:    int64(now.Sub(d.CreationTimestamp.Time).Seconds()),
			Images:        containerImages(containers),
			CPULimitMilli: containersCPULimit(containers),
			MemLimitBytes: containersMemLimit(containers),
		}
		w.Status, w.Issues = workloadHealth(w)
		out = append(out, w)
	}

	// Pod 名以「工作负载名-」开头（Deployment→RS→Pod、STS、DS 都成立），
	// 用它把 Pod 指标汇总到工作负载，省掉一次额外查询。
	for i := range out {
		var cpu, mem int64
		var restarts int32
		var has bool
		prefix := out[i].Name + "-"
		for podName, u := range usage {
			if strings.HasPrefix(podName, prefix) {
				cpu += u.cpuMilli
				mem += u.memBytes
				restarts += u.restarts
				has = true
			}
		}
		if !has {
			continue
		}
		c, m := cpu, mem
		out[i].CPUMilli, out[i].MemBytes = &c, &m
		out[i].Restarts = restarts
		if out[i].CPULimitMilli != nil && *out[i].CPULimitMilli > 0 {
			p := float64(cpu) / float64(*out[i].CPULimitMilli) * 100
			out[i].CPUPercent = &p
		}
		if out[i].MemLimitBytes != nil && *out[i].MemLimitBytes > 0 {
			p := float64(mem) / float64(*out[i].MemLimitBytes) * 100
			out[i].MemPercent = &p
		}
	}

	// 标出被 HPA 接管的工作负载：查一次 HPA 列表就够，不按行查
	if hpas, err := clientset.AutoscalingV2().HorizontalPodAutoscalers(namespace).List(ctx, metav1.ListOptions{}); err == nil {
		type key struct{ ns, kind, name string }
		managed := map[key]*autoscalingv2.HorizontalPodAutoscaler{}
		for i := range hpas.Items {
			h := &hpas.Items[i]
			managed[key{h.Namespace, strings.ToLower(h.Spec.ScaleTargetRef.Kind), h.Spec.ScaleTargetRef.Name}] = h
		}
		for i := range out {
			if h, ok := managed[key{out[i].Namespace, strings.ToLower(out[i].Kind), out[i].Name}]; ok {
				out[i].HPAName = h.Name
				out[i].HPAMax = h.Spec.MaxReplicas
				out[i].HPAMin = 1
				if h.Spec.MinReplicas != nil {
					out[i].HPAMin = *h.Spec.MinReplicas
				}
			}
		}
	}
	return out, nil
}

// ListWorkloadPods 某工作负载下的 Pod（kind/name 为空则列出全部）
func (s *K8SService) ListWorkloadPods(clusterID uint, namespace, kind, name, keyword string, onlyAbnormal bool, page, size int) ([]PodDetail, int64, error) {
	cluster, err := s.clusterRepo.GetByID(clusterID)
	if err != nil {
		return nil, 0, err
	}
	clientset, err := s.createK8sClient(cluster)
	if err != nil {
		return nil, 0, err
	}
	ctx := context.Background()
	usage := s.podUsageMap(clusterID, namespace)
	now := time.Now()

	pods, err := clientset.CoreV1().Pods(namespace).List(ctx, metav1.ListOptions{})
	if err != nil {
		return nil, 0, err
	}

	var out []PodDetail
	for i := range pods.Items {
		pod := &pods.Items[i]
		ownerKind, ownerName := podOwner(pod)
		if name != "" {
			// Deployment 的 Pod owner 是 ReplicaSet（zebra-demo-5f54bd4757），其余同名
			matched := ownerName == name || strings.HasPrefix(ownerName, name+"-")
			if !matched {
				continue
			}
			if kind != "" && kind != "Deployment" && ownerKind != kind {
				continue
			}
		}

		ready := len(pod.Status.ContainerStatuses) > 0
		for _, cs := range pod.Status.ContainerStatuses {
			if !cs.Ready {
				ready = false
			}
		}
		pd := PodDetail{
			Name: pod.Name, Namespace: pod.Namespace, Status: getPodDetailedStatus(pod),
			NodeName: pod.Spec.NodeName, PodIP: pod.Status.PodIP, Ready: ready,
			AgeSeconds:  int64(now.Sub(pod.CreationTimestamp.Time).Seconds()),
			CreatedAt:   pod.CreationTimestamp.Format("2006-01-02 15:04:05"),
			ImageTag:    pod.Annotations["zebraops.io/image-tag"],
			ImageDigest: pod.Annotations["zebraops.io/image-digest"],
		}
		if pod.Status.StartTime != nil {
			t := pod.Status.StartTime.Time
			pd.StartTime = &t
		}
		for _, cs := range pod.Status.ContainerStatuses {
			cd := ContainerDetail{Name: cs.Name, Image: cs.Image, ImageID: cs.ImageID, Ready: cs.Ready, Restarts: cs.RestartCount}
			for _, sc := range pod.Spec.Containers {
				if sc.Name == cs.Name {
					cd.SpecImage = sc.Image
					break
				}
			}
			switch {
			case cs.State.Running != nil:
				cd.State = "running"
			case cs.State.Waiting != nil:
				cd.State, cd.Reason = "waiting", cs.State.Waiting.Reason
			case cs.State.Terminated != nil:
				cd.State, cd.Reason = "terminated", cs.State.Terminated.Reason
			}
			if cs.LastTerminationState.Terminated != nil {
				code := cs.LastTerminationState.Terminated.ExitCode
				cd.LastExitCode = &code
				cd.LastReason = cs.LastTerminationState.Terminated.Reason
			}
			pd.Restarts += cs.RestartCount
			pd.Containers = append(pd.Containers, cd)
		}
		if u, ok := usage[pod.Name]; ok {
			c, m := u.cpuMilli, u.memBytes
			pd.CPUMilli, pd.MemBytes = &c, &m
		}
		out = append(out, pd)
	}

	// 只看异常：非 Running/Succeeded，或有容器处于 waiting（CrashLoopBackOff / ImagePullBackOff 等），
	// 或重启次数 > 0。模型问「有没有起不来的」时不用自己全量拉下来筛。
	if onlyAbnormal {
		abnormal := make([]PodDetail, 0, len(out))
		for _, p := range out {
			bad := p.Status != "Running" && p.Status != "Succeeded"
			for _, c := range p.Containers {
				if c.State == "waiting" || c.LastExitCode != nil {
					bad = true
				}
			}
			if p.Restarts > 0 {
				bad = true
			}
			if bad {
				abnormal = append(abnormal, p)
			}
		}
		out = abnormal
	}

	// 关键字过滤（Pod 名 or IP）与分页都放服务端：真实环境一个服务几十上百个 Pod，
	// 前端全量拉下来既慢又占内存。
	if kw := strings.ToLower(strings.TrimSpace(keyword)); kw != "" {
		filtered := make([]PodDetail, 0, len(out))
		for _, p := range out {
			if strings.Contains(strings.ToLower(p.Name), kw) || strings.Contains(strings.ToLower(p.PodIP), kw) {
				filtered = append(filtered, p)
			}
		}
		out = filtered
	}
	total := int64(len(out))
	if page <= 0 {
		page = 1
	}
	if size <= 0 {
		size = 10
	}
	start := (page - 1) * size
	if start > len(out) {
		start = len(out)
	}
	end := start + size
	if end > len(out) {
		end = len(out)
	}
	return out[start:end], total, nil
}

// podUsageMap 读 metrics.k8s.io；没有 metrics-server 时返回空 map（不当作错误）
func (s *K8SService) podUsageMap(clusterID uint, namespace string) map[string]podUsage {
	res := map[string]podUsage{}
	cluster, err := s.clusterRepo.GetByID(clusterID)
	if err != nil {
		return res
	}
	cfg, err := core.NewRestConfigFromClusterConfig(cluster.ApiServer, cluster.CaCert,
		cluster.ClientCert, cluster.ClientKey, cluster.Token, cluster.SkipVerify)
	if err != nil {
		return res
	}
	cfg.Timeout = 5 * time.Second

	path := "/apis/metrics.k8s.io/v1beta1/pods"
	if namespace != "" {
		path = fmt.Sprintf("/apis/metrics.k8s.io/v1beta1/namespaces/%s/pods", namespace)
	}
	body, err := restGET(cfg, path)
	if err != nil {
		return res
	}
	var list struct {
		Items []struct {
			Metadata struct {
				Name string `json:"name"`
			} `json:"metadata"`
			Containers []struct {
				Usage struct {
					CPU    string `json:"cpu"`
					Memory string `json:"memory"`
				} `json:"usage"`
			} `json:"containers"`
		} `json:"items"`
	}
	if err := json.Unmarshal(body, &list); err != nil {
		return res
	}
	for _, item := range list.Items {
		var u podUsage
		for _, c := range item.Containers {
			u.cpuMilli += parseCPUQuantity(c.Usage.CPU)
			u.memBytes += parseMemQuantity(c.Usage.Memory)
		}
		res[item.Metadata.Name] = u
	}
	return res
}

// restGET 用集群凭据直接打 API Server（metrics.k8s.io 不是 typed client 的一部分）
func restGET(cfg *rest.Config, path string) ([]byte, error) {
	client, err := rest.HTTPClientFor(cfg)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequest(http.MethodGet, strings.TrimSuffix(cfg.Host, "/")+path, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("metrics API %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}
	return body, nil
}

// parseCPUQuantity 把 "12m" / "250000000n" / "1" 转成毫核
func parseCPUQuantity(s string) int64 {
	if s == "" {
		return 0
	}
	mult := int64(1)
	num := s
	switch {
	case strings.HasSuffix(s, "n"):
		mult, num = 1, strings.TrimSuffix(s, "n")
		if v, err := parseInt(num); err == nil {
			return v / 1_000_000
		}
		return 0
	case strings.HasSuffix(s, "u"):
		mult, num = 1, strings.TrimSuffix(s, "u")
		if v, err := parseInt(num); err == nil {
			return v / 1_000
		}
		return 0
	case strings.HasSuffix(s, "m"):
		mult, num = 1, strings.TrimSuffix(s, "m")
	}
	v, err := parseInt(num)
	if err != nil {
		return 0
	}
	return v * mult
}

// parseMemQuantity 把 "16Mi" / "128974848" / "1Gi" 转成字节
func parseMemQuantity(s string) int64 {
	if s == "" {
		return 0
	}
	units := []struct {
		suffix string
		mult   int64
	}{
		{"Ki", 1024}, {"Mi", 1024 * 1024}, {"Gi", 1024 * 1024 * 1024}, {"Ti", 1024 * 1024 * 1024 * 1024},
		{"k", 1000}, {"M", 1000 * 1000}, {"G", 1000 * 1000 * 1000},
	}
	for _, u := range units {
		if strings.HasSuffix(s, u.suffix) {
			if v, err := parseInt(strings.TrimSuffix(s, u.suffix)); err == nil {
				return v * u.mult
			}
			return 0
		}
	}
	if v, err := parseInt(s); err == nil {
		return v
	}
	return 0
}

func parseInt(s string) (int64, error) {
	var v int64
	_, err := fmt.Sscanf(s, "%d", &v)
	return v, err
}

func derefInt32(p *int32) int32 {
	if p == nil {
		return 1
	}
	return *p
}

func podOwner(pod *corev1.Pod) (string, string) {
	refs := pod.GetOwnerReferences()
	if len(refs) == 0 {
		return "", ""
	}
	return refs[0].Kind, refs[0].Name
}

func containerImages(cs []corev1.Container) []string {
	out := make([]string, 0, len(cs))
	for _, c := range cs {
		out = append(out, c.Image)
	}
	return out
}

// containersCPULimit / containersMemLimit：取主容器（第一个）的 limit，够用且不误导
func containersCPULimit(cs []corev1.Container) *int64 {
	if len(cs) == 0 {
		return nil
	}
	if q, ok := cs[0].Resources.Limits[corev1.ResourceCPU]; ok {
		v := q.MilliValue()
		return &v
	}
	return nil
}

func containersMemLimit(cs []corev1.Container) *int64 {
	if len(cs) == 0 {
		return nil
	}
	if q, ok := cs[0].Resources.Limits[corev1.ResourceMemory]; ok {
		v := q.Value()
		return &v
	}
	return nil
}

// workloadHealth 生成状态与异常摘要（前端与小马共用同一套判定）
func workloadHealth(w WorkloadSummary) (string, []string) {
	var issues []string
	if w.Desired > 0 && w.Ready < w.Desired {
		issues = append(issues, fmt.Sprintf("就绪 %d/%d", w.Ready, w.Desired))
	}
	if w.Desired > 0 && w.Ready == 0 {
		return "Down", issues
	}
	if len(issues) > 0 {
		return "Degraded", issues
	}
	return "Healthy", issues
}

// ListNamespaces 列出集群命名空间（工作负载页的命名空间下拉用）
func (s *K8SService) ListNamespaces(clusterID uint) ([]string, error) {
	cluster, err := s.clusterRepo.GetByID(clusterID)
	if err != nil {
		return nil, err
	}
	clientset, err := s.createK8sClient(cluster)
	if err != nil {
		return nil, err
	}
	list, err := clientset.CoreV1().Namespaces().List(context.Background(), metav1.ListOptions{})
	if err != nil {
		return nil, err
	}
	out := make([]string, 0, len(list.Items))
	for _, ns := range list.Items {
		out = append(out, ns.Name)
	}
	return out, nil
}

// WorkloadStats 工作负载统计（放在列表接口里一次返回，前端不用自己算）
type WorkloadStats struct {
	Total     int            `json:"total"`
	Healthy   int            `json:"healthy"`
	Degraded  int            `json:"degraded"`
	Down      int            `json:"down"`
	ByKind    map[string]int `json:"by_kind"`
	ZeroScale int            `json:"zero_scale"` // 副本已缩到 0 的工作负载，不算异常但值得知道
}

// ListWorkloadsFiltered 服务端筛选 + 分页。
//
// 真实环境一个集群几十上百个服务，前端拉全量再本地过滤撑不住：
// 每次刷新都传几十 KB，而且搜索只能在已加载的数据里找。
// 这里按名字/类型/状态过滤，再切片分页，同时把统计一起返回。
func (s *K8SService) ListWorkloadsFiltered(clusterID uint, namespace, keyword, status, sortBy string, page, size int) ([]WorkloadSummary, int64, WorkloadStats, error) {
	all, err := s.ListWorkloads(clusterID, namespace)
	if err != nil {
		return nil, 0, WorkloadStats{}, err
	}

	stats := WorkloadStats{ByKind: map[string]int{}}
	kw := strings.ToLower(strings.TrimSpace(keyword))
	status = strings.TrimSpace(status)

	filtered := make([]WorkloadSummary, 0, len(all))
	for _, w := range all {
		stats.Total++
		stats.ByKind[w.Kind]++
		switch w.Status {
		case "Healthy":
			stats.Healthy++
		case "Degraded":
			stats.Degraded++
		case "Down":
			stats.Down++
		}
		if w.Desired == 0 {
			stats.ZeroScale++
		}
		// 关键字匹配名字或镜像名（找「哪个服务用的是某个镜像」也是常见诉求）
		if kw != "" {
			hit := strings.Contains(strings.ToLower(w.Name), kw)
			if !hit {
				for _, img := range w.Images {
					if strings.Contains(strings.ToLower(img), kw) {
						hit = true
						break
					}
				}
			}
			if !hit {
				continue
			}
		}
		if status != "" && w.Status != status {
			continue
		}
		filtered = append(filtered, w)
	}

	// 默认：异常排前面（降级/不可用要第一屏能看到），同类按名字
	// sort=cpu|mem|restarts 时按指标降序——「哪个服务吃 CPU 最多 / 谁在反复崩」直接出结果，
	// 不用模型自己把所有工作负载拉下来排序。
	rank := map[string]int{"Down": 0, "Degraded": 1, "Healthy": 2}
	val := func(w WorkloadSummary) int64 {
		switch sortBy {
		case "cpu":
			if w.CPUMilli != nil {
				return *w.CPUMilli
			}
		case "mem":
			if w.MemBytes != nil {
				return *w.MemBytes
			}
		case "restarts":
			return int64(w.Restarts)
		}
		return 0
	}
	sort.SliceStable(filtered, func(i, j int) bool {
		if sortBy != "" {
			if vi, vj := val(filtered[i]), val(filtered[j]); vi != vj {
				return vi > vj
			}
		}
		ri, rj := rank[filtered[i].Status], rank[filtered[j].Status]
		if ri != rj {
			return ri < rj
		}
		return filtered[i].Name < filtered[j].Name
	})

	total := int64(len(filtered))
	if page < 1 {
		page = 1
	}
	if size <= 0 {
		size = 20
	}
	start := (page - 1) * size
	if start > len(filtered) {
		start = len(filtered)
	}
	end := start + size
	if end > len(filtered) {
		end = len(filtered)
	}
	return filtered[start:end], total, stats, nil
}

// podRestartMap 每个 Pod 的重启总数（所有容器之和）。
// metrics.k8s.io 不含重启数，得单独读 Pod 状态；一次 list 拿全，避免按 Pod 逐个查。
func (s *K8SService) podRestartMap(clusterID uint, namespace string) map[string]int32 {
	out := map[string]int32{}
	cluster, err := s.clusterRepo.GetByID(clusterID)
	if err != nil {
		return out
	}
	cs, err := s.createK8sClient(cluster)
	if err != nil {
		return out
	}
	pods, err := cs.CoreV1().Pods(namespace).List(context.Background(), metav1.ListOptions{})
	if err != nil {
		return out
	}
	for i := range pods.Items {
		var n int32
		for _, c := range pods.Items[i].Status.ContainerStatuses {
			n += c.RestartCount
		}
		out[pods.Items[i].Name] = n
	}
	return out
}
