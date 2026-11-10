package service

import (
	"context"
	"sort"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// P1：Pod 事件与日志
//
// 排查 CrashLoopBackOff 时真正有用的是「事件」和「上一次容器」的日志——
// 当前容器刚起来就挂了，日志往往是空的。

// PodEvent 归一化后的事件
type PodEvent struct {
	Time    time.Time `json:"time"`
	Type    string    `json:"type"`   // Normal / Warning
	Reason  string    `json:"reason"` // BackOff / FailedMount / OOMKilling …
	Message string    `json:"message"`
	Count   int32     `json:"count"`
	Object  string    `json:"object"` // Pod / ReplicaSet
}

// ListPodEvents 取某个 Pod 相关的事件，按时间倒序
func (s *K8SService) ListPodEvents(clusterID uint, namespace, pod string, limit int) ([]PodEvent, error) {
	cluster, err := s.clusterRepo.GetByID(clusterID)
	if err != nil {
		return nil, err
	}
	clientset, err := s.createK8sClient(cluster)
	if err != nil {
		return nil, err
	}
	ctx := context.Background()

	list, err := clientset.CoreV1().Events(namespace).List(ctx, metav1.ListOptions{})
	if err != nil {
		return nil, err
	}
	if limit <= 0 {
		limit = 50
	}

	out := make([]PodEvent, 0)
	for _, e := range list.Items {
		if e.InvolvedObject.Name != pod {
			continue
		}
		t := e.LastTimestamp.Time
		if t.IsZero() {
			t = e.EventTime.Time
		}
		if t.IsZero() {
			t = e.CreationTimestamp.Time
		}
		out = append(out, PodEvent{
			Time: t, Type: e.Type, Reason: e.Reason, Message: e.Message,
			Count: e.Count, Object: e.InvolvedObject.Kind,
		})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Time.After(out[j].Time) })
	if len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}

// PodLogs 取容器日志；previous=true 取上一次容器（崩溃前那次）的日志
func (s *K8SService) PodLogs(clusterID uint, namespace, pod, container string, tail int64, previous bool, since int64) (string, error) {
	cluster, err := s.clusterRepo.GetByID(clusterID)
	if err != nil {
		return "", err
	}
	clientset, err := s.createK8sClient(cluster)
	if err != nil {
		return "", err
	}
	if tail <= 0 {
		tail = 500
	}
	// 上限 2000 行，避免大日志打爆浏览器
	if tail > 2000 {
		tail = 2000
	}

	opts := &corev1.PodLogOptions{Previous: previous}
	if since > 0 {
		// 跟随最新：只要这个时间点之后的（K8s 只支持「最近 N 秒」）
		secs := time.Now().Unix() - since + 1
		if secs < 1 {
			secs = 1
		}
		opts.SinceSeconds = &secs
	} else {
		opts.TailLines = &tail
	}
	if container != "" {
		opts.Container = container
	}
	req := clientset.CoreV1().Pods(namespace).GetLogs(pod, opts)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	raw, err := req.DoRaw(ctx)
	if err != nil {
		return "", err
	}
	return string(raw), nil
}
