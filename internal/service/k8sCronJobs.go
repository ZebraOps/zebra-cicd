package service

import (
	"context"
	"fmt"
	"sort"
	"time"

	batchv1 "k8s.io/api/batch/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// CronJobItem 定时任务列表项
type CronJobItem struct {
	Name         string `json:"name"`
	Namespace    string `json:"namespace"`
	Schedule     string `json:"schedule"`
	Suspend      bool   `json:"suspend"`
	LastSchedule string `json:"last_schedule"` // 上次调度时间（相对时间）
	Active       int    `json:"active"`        // 正在运行的 Job 数
	Age          string `json:"age"`
	JobCount     int    `json:"job_count"` // 保留的 Job 数（排查时有用）
}

// JobItem Job 运行记录
type JobItem struct {
	Name        string `json:"name"`
	Namespace   string `json:"namespace"`
	CronJob     string `json:"cronjob"`
	Status      string `json:"status"` // Succeeded / Failed / Running
	Succeeded   int    `json:"succeeded"`
	Failed      int    `json:"failed"`
	Completions int32  `json:"completions"`
	StartTime   string `json:"start_time"`
	Duration    string `json:"duration"`
	Age         string `json:"age"`
}

// ListCronJobs 定时任务列表
func (s *K8SService) ListCronJobs(clusterID uint, namespace string) ([]CronJobItem, error) {
	cs, err := s.clientset(clusterID)
	if err != nil {
		return nil, err
	}
	list, err := cs.BatchV1().CronJobs(namespace).List(context.Background(), metav1.ListOptions{})
	if err != nil {
		return nil, fmt.Errorf("获取 CronJob 失败: %w", err)
	}
	jobs, err := cs.BatchV1().Jobs(namespace).List(context.Background(), metav1.ListOptions{})
	if err != nil {
		return nil, fmt.Errorf("获取 Job 失败: %w", err)
	}
	// 按 owner 统计每个 CronJob 有几个 Job（Job 名字是 <cronjob>-<时间戳>）
	jobCount := map[string]int{}
	for i := range jobs.Items {
		if n := cronJobOwner(&jobs.Items[i]); n != "" {
			jobCount[n]++
		}
	}
	now := time.Now()
	out := make([]CronJobItem, 0, len(list.Items))
	for i := range list.Items {
		cj := &list.Items[i]
		last := "-"
		if cj.Status.LastScheduleTime != nil {
			last = formatAge(now.Sub(cj.Status.LastScheduleTime.Time)) + "前"
		}
		suspend := cj.Spec.Suspend != nil && *cj.Spec.Suspend
		out = append(out, CronJobItem{
			Name: cj.Name, Namespace: cj.Namespace, Schedule: cj.Spec.Schedule, Suspend: suspend,
			LastSchedule: last, Active: len(cj.Status.Active), JobCount: jobCount[cj.Name],
			Age: formatAge(now.Sub(cj.CreationTimestamp.Time)),
		})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

// ListJobs Job 运行记录（可按 CronJob 名过滤）
func (s *K8SService) ListJobs(clusterID uint, namespace, cronJob, status string, limit int) ([]JobItem, error) {
	cs, err := s.clientset(clusterID)
	if err != nil {
		return nil, err
	}
	list, err := cs.BatchV1().Jobs(namespace).List(context.Background(), metav1.ListOptions{})
	if err != nil {
		return nil, fmt.Errorf("获取 Job 失败: %w", err)
	}
	now := time.Now()
	out := make([]JobItem, 0, len(list.Items))
	for i := range list.Items {
		job := &list.Items[i]
		owner := cronJobOwner(job)
		if cronJob != "" && owner != cronJob {
			continue
		}
		if status != "" && jobStatus(job) != status { // 只看失败的：模型不用自己筛
			continue
		}
		out = append(out, JobItem{
			Name: job.Name, Namespace: job.Namespace, CronJob: owner,
			Status: jobStatus(job), Succeeded: int(job.Status.Succeeded), Failed: int(job.Status.Failed),
			Completions: completions(job),
			StartTime:   job.CreationTimestamp.Format("2006-01-02 15:04:05"),
			Duration:    jobDuration(job, now),
			Age:         formatAge(now.Sub(job.CreationTimestamp.Time)),
		})
	}
	// 新的在前
	sort.Slice(out, func(i, j int) bool { return out[i].StartTime > out[j].StartTime })
	if limit > 0 && len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}

func cronJobOwner(job *batchv1.Job) string {
	for _, ref := range job.OwnerReferences {
		if ref.Kind == "CronJob" {
			return ref.Name
		}
	}
	return ""
}

func jobStatus(job *batchv1.Job) string {
	if job.Status.Failed > 0 {
		return "Failed"
	}
	if job.Status.Active > 0 {
		return "Running"
	}
	if job.Status.Succeeded > 0 || job.Status.CompletionTime != nil {
		return "Succeeded"
	}
	return "Pending"
}

func completions(job *batchv1.Job) int32 {
	if job.Spec.Completions != nil {
		return *job.Spec.Completions
	}
	return 1
}

func jobDuration(job *batchv1.Job, now time.Time) string {
	end := now
	if job.Status.CompletionTime != nil {
		end = job.Status.CompletionTime.Time
	}
	if job.Status.StartTime == nil {
		return "-"
	}
	d := end.Sub(job.Status.StartTime.Time)
	if d < time.Minute {
		return fmt.Sprintf("%ds", int(d.Seconds()))
	}
	return fmt.Sprintf("%dm%ds", int(d.Minutes()), int(d.Seconds())%60)
}
