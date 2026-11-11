package service

import (
	"context"
	"fmt"
	"strings"
)

// P3：诊断上下文包
//
// 小马拿到的不该是「定位信息」（cluster_id/pod 名），而是「现场」：
// 工作负载状态、Pod 明细、事件、日志尾。服务端组装，前端只传定位。
// 日志尾压到 8KB 以内，避免把 prompt 撑爆。

// DiagnosisContext 交给小马的现场快照
type DiagnosisContext struct {
	Source       string           `json:"source"`
	ClusterID    uint             `json:"cluster_id"`
	Namespace    string           `json:"namespace"`
	Workload     *WorkloadSummary `json:"workload,omitempty"`
	Pods         []PodDetail      `json:"pods,omitempty"`
	TotalPods    int              `json:"total_pods"`
	ProblemPods  int              `json:"problem_pods"`
	Events       []PodEvent       `json:"events,omitempty"`
	LogTail      string           `json:"log_tail,omitempty"`
	LogPrevious  bool             `json:"log_previous"`
	LogTruncated bool             `json:"log_truncated"`
	Summary      string           `json:"summary"`
}

const maxLogTailBytes = 8 * 1024

// BuildDiagnosisContext 组装某个工作负载 / Pod 的现场
func (s *K8SService) BuildDiagnosisContext(clusterID uint, namespace, workload, kind, pod string) (*DiagnosisContext, error) {
	ctx := &DiagnosisContext{
		Source: "k8s_pod", ClusterID: clusterID, Namespace: namespace,
	}
	if namespace == "" {
		namespace = "default"
		ctx.Namespace = namespace
	}

	// 工作负载摘要
	if workload != "" {
		list, err := s.ListWorkloads(clusterID, namespace)
		if err == nil {
			for i := range list {
				if list[i].Name == workload && (kind == "" || list[i].Kind == kind) {
					ctx.Workload = &list[i]
					break
				}
			}
		}
		if ctx.Workload == nil {
			ctx.Source = "k8s_workload"
		}
	}

	// Pod 明细：先取全量（上限 1000），再挑「有问题的」喂给模型。
	// 真实环境一个服务几十上百个 Pod，按页截断前 N 个会把真正出问题的挡在外面。
	allPods, allTotal, err := s.ListWorkloadPods(clusterID, namespace, kind, workload, "", false, 1, 1000)
	if err != nil {
		return nil, err
	}
	ctx.TotalPods = int(allTotal)

	problem, healthy := splitPodsByHealth(allPods)
	ctx.ProblemPods = len(problem)

	picked := make([]PodDetail, 0, 12)
	picked = append(picked, problem...)
	if len(picked) > 10 {
		picked = picked[:10]
	}
	if len(picked) < 12 {
		for _, p := range healthy {
			if len(picked) >= 12 {
				break
			}
			picked = append(picked, p)
		}
	}
	pods := picked
	ctx.Pods = pods

	target := pod
	if target == "" && len(pods) > 0 {
		// 优先挑不健康的那个
		for _, p := range pods {
			if !p.Ready || p.Restarts > 0 {
				target = p.Name
				break
			}
		}
		if target == "" {
			target = pods[0].Name
		}
	}
	if target == "" {
		return ctx, nil
	}

	// 事件
	if ev, err := s.ListPodEvents(clusterID, namespace, target, 20); err == nil {
		ctx.Events = ev
	}

	// 日志尾：重启过的 Pod 先看上一次容器（崩溃前那次），否则看当前
	container := ""
	previous := false
	for _, p := range pods {
		if p.Name != target {
			continue
		}
		if len(p.Containers) > 0 {
			container = p.Containers[0].Name
			// 有 last_exit_code 说明容器至少挂过一次，崩溃前的日志更有价值
			if p.Containers[0].LastExitCode != nil {
				previous = true
			}
		}
	}
	text, err := s.PodLogs(clusterID, namespace, target, container, 200, previous, 0)
	if err == nil && strings.TrimSpace(text) != "" {
		if len(text) > maxLogTailBytes {
			text = text[len(text)-maxLogTailBytes:]
			ctx.LogTruncated = true
		}
		ctx.LogTail = text
		ctx.LogPrevious = previous
	}

	ctx.Summary = renderDiagnosisSummary(ctx, target)
	return ctx, nil
}

// renderDiagnosisSummary 把现场压成一段人读的文本，作为消息正文的一部分
func renderDiagnosisSummary(c *DiagnosisContext, pod string) string {
	var b strings.Builder
	b.WriteString("【现场快照】\n")
	if c.Workload != nil {
		fmt.Fprintf(&b, "工作负载：%s %s，就绪 %d/%d，状态 %s\n",
			c.Workload.Kind, c.Workload.Name, c.Workload.Ready, c.Workload.Desired, c.Workload.Status)
		if c.Workload.CPUMilli != nil {
			fmt.Fprintf(&b, "资源：CPU %dm，内存 %.1f MiB\n", *c.Workload.CPUMilli, float64(*c.Workload.MemBytes)/1024/1024)
		}
	} else if c.Namespace != "" {
		fmt.Fprintf(&b, "命名空间：%s\n", c.Namespace)
	}
	if c.TotalPods > 0 {
		fmt.Fprintf(&b, "Pod 总数：%d，其中异常 %d 个\n", c.TotalPods, c.ProblemPods)
	}
	if pod != "" {
		fmt.Fprintf(&b, "Pod：%s\n", pod)
	}
	if len(c.Events) > 0 {
		b.WriteString("事件：\n")
		for i, e := range c.Events {
			if i >= 8 {
				b.WriteString("  …\n")
				break
			}
			fmt.Fprintf(&b, "  [%s] %s %s: %s\n", e.Time.Format("15:04:05"), e.Type, e.Reason, e.Message)
		}
	}
	if c.LogTail != "" {
		label := "当前容器"
		if c.LogPrevious {
			label = "上一次容器（崩溃前）"
		}
		fmt.Fprintf(&b, "日志（%s，最近 200 行%s）：\n```\n%s\n```\n", label, map[bool]string{true: "，已截断"}[c.LogTruncated], c.LogTail)
	}
	return b.String()
}

var _ = context.Background

// splitPodsByHealth 把 Pod 分成「有问题」和「正常」两组。
// 判定：未就绪 / 有重启 / 容器非 running / 有过退出码 → 有问题。
func splitPodsByHealth(pods []PodDetail) (problem, healthy []PodDetail) {
	for _, p := range pods {
		bad := !p.Ready || p.Restarts > 0
		if !bad {
			for _, c := range p.Containers {
				if c.State != "running" || c.LastExitCode != nil {
					bad = true
					break
				}
			}
		}
		if bad {
			problem = append(problem, p)
		} else {
			healthy = append(healthy, p)
		}
	}
	return problem, healthy
}
