package service

import (
	"context"
	"fmt"
	corev1 "k8s.io/api/core/v1"
	"sort"
	"strings"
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

// ---------- 定时任务的运维动作：暂停/恢复、手动触发、看 Job 日志 ----------
//
// 为什么这三个必须进平台：CronJob 出问题时，值班人第一句话是「上次跑成功没有」
// 和「现在能不能立刻跑一次」。没有这两个能力，只能登录跳板机敲 kubectl，
// 而 kubectl 输出的东西不会进平台审计。

// SetCronJobSuspend 暂停 / 恢复定时任务
//
// 暂停用的是 spec.suspend，不删对象：暂停期间已经创建的 Job 不受影响，
// 恢复后按 cron 继续调度（不会补跑错过的时间点，这一点要在 UI 上说清楚）。
func (s *K8SService) SetCronJobSuspend(clusterID uint, namespace, name string, suspend bool) error {
	cs, err := s.clientset(clusterID)
	if err != nil {
		return err
	}
	cj, err := cs.BatchV1().CronJobs(namespace).Get(context.Background(), name, metav1.GetOptions{})
	if err != nil {
		return fmt.Errorf("读取 CronJob 失败: %w", err)
	}
	cj.Spec.Suspend = &suspend
	if _, err := cs.BatchV1().CronJobs(namespace).Update(context.Background(), cj, metav1.UpdateOptions{}); err != nil {
		return fmt.Errorf("更新 CronJob 失败: %w", err)
	}
	return nil
}

// TriggerCronJob 立刻跑一次（等价 kubectl create job --from=cronjob/xxx）
//
// 生成的 Job 名字带时间戳：同名 Job 不允许重复创建，而「立刻跑一次」常常连点两下。
func (s *K8SService) TriggerCronJob(clusterID uint, namespace, name string) (string, error) {
	cs, err := s.clientset(clusterID)
	if err != nil {
		return "", err
	}
	cj, err := cs.BatchV1().CronJobs(namespace).Get(context.Background(), name, metav1.GetOptions{})
	if err != nil {
		return "", fmt.Errorf("读取 CronJob 失败: %w", err)
	}
	job := &batchv1.Job{
		ObjectMeta: metav1.ObjectMeta{
			Name:      fmt.Sprintf("%s-manual-%d", name, time.Now().Unix()),
			Namespace: namespace,
			Labels:    map[string]string{"zebraops/triggered-from": name, "zebraops/trigger": "manual"},
			// 挂到 CronJob 名下：否则删掉 CronJob 后这个 Job 变成孤儿，
			// 既没人清理也看不出它是谁触发的（历史遗留问题）
			OwnerReferences: []metav1.OwnerReference{{
				APIVersion: "batch/v1",
				Kind:       "CronJob",
				Name:       cj.Name,
				UID:        cj.UID,
				Controller: ptrBool(true),
			}},
		},
		Spec: cj.Spec.JobTemplate.Spec,
	}
	created, err := cs.BatchV1().Jobs(namespace).Create(context.Background(), job, metav1.CreateOptions{})
	if err != nil {
		return "", fmt.Errorf("创建 Job 失败: %w", err)
	}
	return created.Name, nil
}

// GetJobLogs 取某个 Job 的日志（取最新一个 Pod 的容器日志，按行截断）
//
// 只取一个 Pod：本平台的运维场景是「看看这次跑挂在哪」，多 Pod 并行时
// 逐个拼起来反而看不清；需要全量请用 kubectl logs -l。末尾要标明截断了多少行，
// 否则读者会以为日志就那么长。
func (s *K8SService) GetJobLogs(clusterID uint, namespace, jobName string, tailLines int) (string, error) {
	cs, err := s.clientset(clusterID)
	if err != nil {
		return "", err
	}
	if tailLines <= 0 || tailLines > 2000 {
		tailLines = 300
	}
	pods, err := cs.CoreV1().Pods(namespace).List(context.Background(), metav1.ListOptions{
		LabelSelector: "job-name=" + jobName,
	})
	if err != nil {
		return "", fmt.Errorf("查询 Job 的 Pod 失败: %w", err)
	}
	if len(pods.Items) == 0 {
		return "", fmt.Errorf("Job %s 还没有 Pod（可能刚创建，或已被清理）", jobName)
	}
	// 取最新创建的那个（重试会产生多个 Pod）
	latest := pods.Items[0]
	for i := range pods.Items {
		if pods.Items[i].CreationTimestamp.After(latest.CreationTimestamp.Time) {
			latest = pods.Items[i]
		}
	}
	container := ""
	if len(latest.Spec.Containers) > 0 {
		container = latest.Spec.Containers[0].Name
	}
	limit := int64(tailLines)
	req := cs.CoreV1().Pods(namespace).GetLogs(latest.Name, &corev1.PodLogOptions{
		Container: container, TailLines: &limit,
	})
	raw, err := req.Do(context.Background()).Raw()
	if err != nil {
		return "", fmt.Errorf("读取日志失败（Pod %s，容器 %s）: %w", latest.Name, container, err)
	}
	text := string(raw)
	lines := len(strings.Split(strings.TrimRight(text, "\n"), "\n"))
	header := fmt.Sprintf("# Job %s / Pod %s / 容器 %s（最多 %d 行）\n", jobName, latest.Name, container, tailLines)
	if len(pods.Items) > 1 {
		header += fmt.Sprintf("# 注意：该 Job 有 %d 个 Pod，这里只显示最新一个\n", len(pods.Items))
	}
	return header + text + fmt.Sprintf("\n# （共 %d 行）", lines), nil
}

// ptrBool 取 bool 指针：k8s 的 OwnerReference.Controller 是 *bool，
// 用指针区分「没设置」和「设为 false」。
func ptrBool(b bool) *bool { return &b }
