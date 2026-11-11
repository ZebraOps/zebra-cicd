package service

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/ZebraOps/ZebraCICD/config"
	"github.com/ZebraOps/ZebraCICD/internal/core"
	"github.com/ZebraOps/ZebraCICD/internal/model"
	"github.com/ZebraOps/ZebraCICD/pkg/log"
	"github.com/ZebraOps/ZebraCICD/pkg/queue"
	"github.com/samber/lo"
	"gopkg.in/yaml.v2"
	"gorm.io/gorm"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	appsv1apply "k8s.io/client-go/applyconfigurations/apps/v1"
	corev1apply "k8s.io/client-go/applyconfigurations/core/v1"
	metav1apply "k8s.io/client-go/applyconfigurations/meta/v1"
	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/kubernetes"
)

// TaskEnqueuer 把「入队」抽成接口：既让 service 不直接依赖 asynq 客户端，
// 也让测试能注入一个必然失败的实现，覆盖「Redis 挂了任务怎么办」这条路径。
type TaskEnqueuer interface {
	EnqueueDeployTask(taskID uint) error
}

type DeployService struct {
	db          *gorm.DB
	cfg         *config.Config
	gitlab      *core.GitLabClient
	harbor      *core.HarborClient
	jenkins     *core.JenkinsClient
	k8s         *core.K8sClient
	queueClient TaskEnqueuer
}
type JenkinsBuildResult struct {
	JobName     string
	BuildNumber int
	QueueID     int
}

// int32Ptr 返回指向int32值的指针
func int32Ptr(i int32) *int32 {
	return &i
}

// getK8sClient 根据集群ID获取K8s客户端
func (s *DeployService) getK8sClient(clusterID uint) (*kubernetes.Clientset, error) {
	// 从数据库获取K8s集群配置
	var cluster model.K8SCluster
	if err := s.db.First(&cluster, clusterID).Error; err != nil {
		return nil, err
	}

	// 使用core包中的方法创建客户端
	return core.NewK8sClientFromClusterConfig(
		cluster.ApiServer,
		cluster.CaCert,
		cluster.ClientCert,
		cluster.ClientKey,
		cluster.Token,
		cluster.SkipVerify,
	)
}

func NewDeployService(db *gorm.DB, cfg *config.Config, queueClient *queue.Client) *DeployService {
	gc := core.NewGitLabClient(cfg.GitLabURL, cfg.GitLabToken)
	hc := core.NewHarborClient(cfg.HarborURL)
	jc := core.NewJenkinsClient(cfg.JenkinsURL, cfg.JenkinsUser, cfg.JenkinsPass)

	return &DeployService{
		db:          db,
		cfg:         cfg,
		gitlab:      gc,
		harbor:      hc,
		jenkins:     jc,
		queueClient: queueClient,
	}
}

// resolveImageTag 决定本次发布用的镜像 tag。
//
// 回滚任务沿用源任务构建好的 tag（重新生成就会指向不存在的镜像）；
// 正常发布用当前时间戳，保证每次发布都是独立镜像。
func resolveImageTag(t *model.DeployTask) {
	if t.ImageTag == "" {
		t.ImageTag = time.Now().Format("20060102150405")
	}
}

// 进行中的任务状态：这些状态下同一个「应用 × 环境」不允许再建新任务，
// 否则两次发布会同时改一个 Deployment，谁最后 apply 谁赢，另一条还显示成功。
var activeTaskStatuses = []string{TaskStatusPending, TaskStatusBuilding, TaskStatusPushing, TaskStatusDeploying}

// TaskInFlightError 表示同应用同环境已有进行中的任务。
type TaskInFlightError struct {
	TaskID uint
	Status string
}

func (e *TaskInFlightError) Error() string {
	return fmt.Sprintf("该应用在这个环境下已有进行中的任务 #%d（%s），等它结束后再发",
		e.TaskID, e.Status)
}

// activeTaskFor 查同应用同环境下正在执行的任务
func (s *DeployService) activeTaskFor(appID, envID uint) *model.DeployTask {
	if appID == 0 || envID == 0 {
		return nil
	}
	var t model.DeployTask
	err := s.db.Where("project_id = ? AND env_id = ? AND status IN ?", appID, envID, activeTaskStatuses).
		Order("id DESC").First(&t).Error
	if err != nil {
		return nil
	}
	return &t
}

func (s *DeployService) CreateTask(t *model.DeployTask) error {
	// 互斥：并发发布会互相覆盖，这是最难排查的一类"莫名回退"。
	if active := s.activeTaskFor(t.ProjectID, t.EnvID); active != nil {
		return &TaskInFlightError{TaskID: active.ID, Status: active.Status}
	}
	return s.createTaskUnlocked(t)
}

func (s *DeployService) createTaskUnlocked(t *model.DeployTask) error {
	if err := s.createTaskRecord(t); err != nil {
		return err
	}
	return s.enqueueOrFail(t.ID)
}

// createTaskRecord 只落库、不入队。批量发布要一次建 N 条任务但只让第一条开始跑。
func (s *DeployService) createTaskRecord(t *model.DeployTask) error {
	t.Status = TaskStatusPending
	resolveImageTag(t)
	// 建单即给一句说明，列表里不会出现「状态 PENDING、原因空白」的行
	if t.SkipBuild {
		if t.RollbackFrom > 0 {
			t.Message = fmt.Sprintf("回滚任务已创建：回到任务 #%d 的镜像 %s（跳过构建）", t.RollbackFrom, t.ImageTag)
		} else {
			t.Message = fmt.Sprintf("任务已创建：沿用镜像 %s（跳过构建）", t.ImageTag)
		}
	} else {
		t.Message = "任务已创建，排队等待执行"
	}

	if err := s.db.Create(t).Error; err != nil {
		// 预检查有并发窗口，兜底靠部分唯一索引 uniq_active_task_per_env
		if strings.Contains(err.Error(), "uniq_active_task_per_env") {
			return &TaskInFlightError{TaskID: 0, Status: "进行中"}
		}
		return err
	}

	// PENDING 是 CreateTask 直接插入的，不经过状态机，所以这里补一条时间线起点
	if err := s.db.Exec(
		`INSERT INTO deploy_task_events (task_id, "from", "to", message, created_at) VALUES (?, ?, ?, ?, ?)`,
		t.ID, "", TaskStatusPending, t.Message, time.Now(),
	).Error; err != nil {
		log.S().Errorf("Task %d: 写入创建事件失败: %v", t.ID, err)
	}
	return nil
}

// enqueueOrFail 入队；失败时把任务落到 FAILED 并写清原因。
// 单独抽出来是为了能脱离「建单」直接测这条失败路径（建单要真库拿自增 ID）。
func (s *DeployService) enqueueOrFail(taskID uint) error {
	if s.queueClient == nil {
		return nil
	}
	if err := s.queueClient.EnqueueDeployTask(taskID); err != nil {
		// 入队失败没有后续重试：任务会永远停在 PENDING，用户看到一行「等待中」
		// 却什么都不会发生。这里直接落 FAILED 并把原因写进 message/时间线。
		msg := fmt.Sprintf("任务入队失败（队列不可用）: %v", err)
		s.applyTaskStatus(taskID, TaskStatusPending, TaskStatusFailed, msg)
		return fmt.Errorf("%s", msg)
	}
	return nil
}

// ListTasks 分页查询部署任务（发布中心列表用）。
// 之前前端只能看自己这个浏览器会话里创建的任务（sessionStorage 存 id 逐个轮询），
// 刷新页面、换个人、换台机器就什么都看不到——所以补一个服务端列表。
func (s *DeployService) ListTasks(status string, projectID, envID uint, page, size int) ([]model.DeployTask, int64, error) {
	base := func() *gorm.DB {
		q := s.db.Model(&model.DeployTask{})
		if status != "" {
			q = q.Where("status = ?", status)
		}
		if projectID > 0 {
			q = q.Where("project_id = ?", projectID)
		}
		if envID > 0 {
			q = q.Where("env_id = ?", envID)
		}
		return q
	}

	var total int64
	if err := base().Count(&total).Error; err != nil {
		return nil, 0, err
	}

	var tasks []model.DeployTask
	if err := base().Order("id DESC").Offset((page - 1) * size).Limit(size).Find(&tasks).Error; err != nil {
		return nil, 0, err
	}
	return tasks, total, nil
}

// GetTaskEvents 返回一个任务的状态迁移时间线（按发生顺序）。
func (s *DeployService) GetTaskEvents(taskID uint) ([]model.DeployTaskEvent, error) {
	var events []model.DeployTaskEvent
	if err := s.db.Where("task_id = ?", taskID).Order("id ASC").Find(&events).Error; err != nil {
		return nil, err
	}
	return events, nil
}

// repoForTask 解析任务对应的仓库。
//
// 历史遗留：DeployTask.ProjectID 在前后端含义不一致——前端下拉框传的是「应用 id」，
// 而 pipeline 一直把它当「仓库 id」用。两者恰好相等时看不出问题，不等时就会
// 用错仓库（拉错代码、触发错 Jenkins job），而且不会报错。
// 现在统一：先按「应用」解析（应用上有 repo_id），解析不到再退回按仓库 id，
// 保证老任务照样能跑。
func (s *DeployService) repoForTask(task *model.DeployTask) (model.Repo, error) {
	var app model.Application
	if err := s.db.First(&app, task.ProjectID).Error; err == nil && app.RepoID > 0 {
		var repo model.Repo
		if err := s.db.First(&repo, app.RepoID).Error; err == nil {
			return repo, nil
		}
		log.S().Warnf("Task %d: 应用 %d 指向的仓库 %d 不存在，退回按仓库 id 解析", task.ID, app.ID, app.RepoID)
	}

	var repo model.Repo
	if err := s.db.First(&repo, task.ProjectID).Error; err != nil {
		return repo, fmt.Errorf("failed to get repo: %v", err)
	}
	return repo, nil
}

// repoForTaskWithTemplates 带构建模板预加载（triggerJenkinsBuild 用）
func (s *DeployService) repoForTaskWithTemplates(task *model.DeployTask) (model.Repo, error) {
	repo, err := s.repoForTask(task)
	if err != nil {
		return repo, err
	}
	if err := s.db.Preload("Templates").First(&repo, repo.ID).Error; err != nil {
		return repo, fmt.Errorf("failed to load repo templates: %v", err)
	}
	return repo, nil
}

// repoForTaskWithDeploymentTemplates 带部署模板预加载（deployToK8s 用）
func (s *DeployService) repoForTaskWithDeploymentTemplates(task *model.DeployTask) (model.Repo, error) {
	repo, err := s.repoForTask(task)
	if err != nil {
		return repo, err
	}
	if err := s.db.Preload("DeploymentTemplates").First(&repo, repo.ID).Error; err != nil {
		return repo, fmt.Errorf("failed to load deployment templates: %v", err)
	}
	return repo, nil
}

// ReclaimStaleTasks 把「长时间没有推进」的非终态任务标记为失败。
//
// 场景：worker 在构建途中被重启/崩溃（容器重建、断电），任务行会永远停在
// BUILDING，页面上就一直显示「构建中」，用户看不出它是死是活。
// 判据用 updated_at 而不是 started_at：Asynq 重试时会刷新状态，只要有推进就不会被误杀；
// 阈值要大于 asynq.Timeout（35m），否则正常的慢构建会被误判。
func (s *DeployService) ReclaimStaleTasks(timeout time.Duration) (int64, error) {
	if timeout <= 0 {
		timeout = 40 * time.Minute
	}
	cutoff := time.Now().Add(-timeout)
	now := time.Now()

	res := s.db.Model(&model.DeployTask{}).
		Where("status IN ?", []string{TaskStatusBuilding, TaskStatusPushing, TaskStatusDeploying}).
		Where("updated_at < ?", cutoff).
		Updates(map[string]interface{}{
			"status":      TaskStatusFailed,
			"message":     fmt.Sprintf("任务超时：%d 分钟没有推进（worker 重启或崩溃），已自动置为失败", int(timeout.Minutes())),
			"finished_at": now,
			"updated_at":  now,
		})
	if res.Error != nil {
		return 0, res.Error
	}
	if res.RowsAffected > 0 {
		log.S().Warnf("回收僵死任务 %d 个（超过 %v 未推进）", res.RowsAffected, timeout)
	}
	return res.RowsAffected, nil
}

// Redeploy 以一条历史任务为模板，重新建一条新任务并排队。
//
// 为什么不直接重跑原任务：发布是有审计意义的动作，同一条记录被改成第二次执行
// 会让「谁在什么时候发了什么」变得不可追溯。新开一条，原记录的结论和时间线都留着。
func (s *DeployService) Redeploy(taskID uint) (*model.DeployTask, error) {
	var origin model.DeployTask
	if err := s.db.First(&origin, taskID).Error; err != nil {
		return nil, fmt.Errorf("原任务不存在: %w", err)
	}
	return s.createRedeployTask(origin)
}

// copyTaskForRedeploy 是纯函数：只复制「发布需要哪些参数」，不碰数据库。
// 抽出来单测，避免以后加字段时漏掉复制（漏了就会用默认值发布，很危险）。
func copyTaskForRedeploy(origin model.DeployTask) model.DeployTask {
	return model.DeployTask{
		ProjectID:      origin.ProjectID,
		EnvID:          origin.EnvID,
		GitRef:         origin.GitRef,
		K8sClusterID:   origin.K8sClusterID,
		K8sNamespace:   origin.K8sNamespace,
		JenkinsJobName: origin.JenkinsJobName,
		HarborProject:  origin.HarborProject,
		ImageName:      origin.ImageName,
		DeploymentName: origin.DeploymentName,
	}
}

func (s *DeployService) createRedeployTask(origin model.DeployTask) (*model.DeployTask, error) {
	t := copyTaskForRedeploy(origin)
	if err := s.CreateTask(&t); err != nil {
		return nil, err
	}
	return &t, nil
}

// GetBuildLog 取这次发布对应的 Jenkins 构建日志。
//
// 退化顺序：Jenkins 构建号 → 本地 log_path 文件 → 明确报错说明为什么没有。
// 不返回空字符串，因为「空日志」和「取不到日志」对排障的人含义完全不同。
func (s *DeployService) GetBuildLog(taskID uint) (string, string, error) {
	var task model.DeployTask
	if err := s.db.First(&task, taskID).Error; err != nil {
		return "", "", fmt.Errorf("任务不存在: %w", err)
	}

	if task.JenkinsBuildNumber > 0 && s.jenkins != nil {
		logText, err := s.jenkins.GetBuildConsoleLog(task.JenkinsJobName, task.JenkinsBuildNumber)
		if err == nil {
			return logText, fmt.Sprintf("jenkins: %s #%d", task.JenkinsJobName, task.JenkinsBuildNumber), nil
		}
		// Jenkins 取不到时退回本地文件，并把 Jenkins 的错误带进 source，别静默降级
		if task.LogPath != "" {
			if data, ferr := os.ReadFile(task.LogPath); ferr == nil {
				return string(data), fmt.Sprintf("file: %s（Jenkins 取日志失败: %v）", task.LogPath, err), nil
			}
		}
		return "", "", fmt.Errorf("Jenkins 日志获取失败: %w", err)
	}

	if task.LogPath != "" {
		if data, err := os.ReadFile(task.LogPath); err == nil {
			return string(data), "file: " + task.LogPath, nil
		}
	}

	return "", "", fmt.Errorf("这条任务没有可查看的构建日志：还没触发 Jenkins 构建（当前状态 %s），或构建号未记录", task.Status)
}

// ProcessDeploymentTask 由 Asynq worker 调用，执行完整的 Jenkins→Harbor→K8s 流程。
func (s *DeployService) ProcessDeploymentTask(ctx context.Context, taskID uint) error {
	var task model.DeployTask
	if err := s.db.First(&task, taskID).Error; err != nil {
		return fmt.Errorf("load task %d: %w", taskID, err)
	}

	// 幂等保护：已成功则跳过（Asynq 重试时不重复执行）
	if task.Status == TaskStatusSuccess {
		return nil
	}

	// 每个阶段开头都看一眼有没有被取消：worker 是长任务，用户按下取消后要尽快停
	if s.cancelled(taskID) {
		log.S().Infof("Task %d: 已被取消，停止执行", taskID)
		return errCancelled
	}

	if task.SkipBuild {
		// 回滚：镜像已经在 Harbor 里，直接从「推送验证」继续，不碰 Jenkins
		s.updateTaskStatus(taskID, TaskStatusBuilding,
			fmt.Sprintf("回滚：跳过 Jenkins 构建，沿用镜像 tag %s", task.ImageTag))
	} else {
		// 1. 开始构建阶段
		s.updateTaskStatus(taskID, TaskStatusBuilding, "开始Jenkins构建流程")

		// 2. 触发Jenkins构建
		buildResult, err := s.triggerJenkinsBuild(&task)
		if err != nil {
			s.updateTaskStatus(taskID, TaskStatusFailed, fmt.Sprintf("Jenkins构建失败: %v", err))
			return err
		}

		// C19：构建号必须落库，否则页面上的「构建日志」无从取起
		// （Jenkins 的 console 是按 job + buildNumber 取）。
		// 写失败不影响主流程，但要记日志——不然用户点「查看日志」会莫名说没有日志。
		if err := s.db.Model(&model.DeployTask{}).Where("id = ?", taskID).
			Update("jenkins_build_number", buildResult.BuildNumber).Error; err != nil {
			log.S().Errorf("Task %d: 记录 Jenkins 构建号失败（job=%s #%d）: %v",
				taskID, buildResult.JobName, buildResult.BuildNumber, err)
		}

		// 3. 等待构建完成
		if !s.waitForJenkinsBuild(ctx, taskID, buildResult.JobName, buildResult.BuildNumber) {
			if s.cancelled(taskID) {
				return errCancelled // 状态已是 CANCELLED，不要再改成 FAILED
			}
			s.updateTaskStatus(taskID, TaskStatusFailed, "Jenkins构建失败或超时")
			return fmt.Errorf("jenkins build failed or timed out: job=%s build=%d", buildResult.JobName, buildResult.BuildNumber)
		}
	}

	// 4. 开始推送阶段
	if s.cancelled(taskID) {
		return errCancelled
	}
	s.updateTaskStatus(taskID, TaskStatusPushing, "开始推送镜像到Harbor")
	log.S().Infof("pushing image: project=%s name=%s tag=%s", task.HarborProject, task.ImageName, task.ImageTag)

	// 5. 验证镜像推送
	// C11：verifyImageInHarbor 现在返回 (found, err)。err 表示「Harbor 查不了」（401/403/5xx/网络），
	// 不能再和「镜像不存在」折叠成同一句「Harbor镜像验证失败」——排障时分不清是鉴权挂了还是真的没推。
	found, harborErr := s.verifyImageInHarbor(task.HarborProject, task.ImageName, task.ImageTag)
	if harborErr != nil {
		msg := harborVerifyFailureMessage(task.HarborProject, task.ImageName, task.ImageTag, harborErr)
		s.updateTaskStatus(taskID, TaskStatusFailed, msg)
		log.S().Errorf("Task %d: %s", taskID, msg)
		return fmt.Errorf("%s", msg)
	}
	if !found {
		msg := fmt.Sprintf("Harbor镜像验证失败: %s/%s:%s 不在 Harbor 标签列表中（镜像未推送）",
			task.HarborProject, task.ImageName, task.ImageTag)
		s.updateTaskStatus(taskID, TaskStatusFailed, msg)
		return fmt.Errorf("harbor image not found: %s/%s:%s", task.HarborProject, task.ImageName, task.ImageTag)
	}

	// 5.1 解析镜像 digest：按 digest 部署，保证「发布记录」与「实际运行的镜像」一一对应
	if dg, err := s.harbor.GetImageDigest(task.HarborProject, task.ImageName, task.ImageTag); err != nil {
		// 取不到不阻断发布，退回 tag 部署（老 registry / 代理剥头 / 权限不足都可能）
		log.S().Warnf("Task %d: 解析镜像 digest 失败，退回按 tag 部署: %v", taskID, err)
		s.updateTaskMessage(taskID, fmt.Sprintf("镜像 digest 未取到，按 tag %s 部署", task.ImageTag))
	} else if dg != "" {
		task.ImageDigest = dg
		if err := s.db.Model(&model.DeployTask{}).Where("id = ?", taskID).
			Update("image_digest", dg).Error; err != nil {
			log.S().Warnf("Task %d: 保存 digest 失败: %v", taskID, err)
		}
		log.S().Infof("Task %d: 镜像 digest = %s（按 digest 部署）", taskID, dg)
	}

	// 6. 开始部署阶段
	if s.cancelled(taskID) {
		return errCancelled
	}
	s.updateTaskStatus(taskID, TaskStatusDeploying, "开始部署到K8s集群")

	// 7. 部署到K8s
	if err := s.deployToK8s(&task); err != nil {
		msg := fmt.Sprintf("K8s部署失败: %v", err)
		// 只有本次真的把状态落成 FAILED 才回滚：避免重试/并发重复回滚
		if s.updateTaskStatusOk(taskID, TaskStatusFailed, msg) {
			s.maybeAutoRollback(&task, msg)
		}
		return err
	}

	// 8. 部署成功（deployToK8s 会把「已就绪 N/N Pod」写进 task.Message）
	msg := "部署成功完成"
	if task.Message != "" {
		msg = "部署成功完成：" + task.Message
	}
	s.updateTaskStatus(taskID, TaskStatusSuccess, msg)
	return nil
}

// triggerJenkinsBuild 触发Jenkins构建
func (s *DeployService) triggerJenkinsBuild(task *model.DeployTask) (*core.JenkinsBuildResult, error) {
	// 1. 解析仓库并拿到构建模板
	repo, err := s.repoForTaskWithTemplates(task)
	if err != nil {
		return nil, err
	}

	// 2. 选构建模板：优先「应用 × 环境」的部署配置，没配才回退仓库第一个
	buildTemplate, err := s.buildTemplateForTask(task, repo)
	if err != nil {
		return nil, err
	}

	// 3. 检查 Jenkins Job 是否存在，不存在则创建
	jobExists, err2 := s.jenkins.CheckJobExists(buildTemplate.Name)
	if err2 != nil {
		return nil, fmt.Errorf("failed to check job existence: %v", err2)
	}

	if !jobExists {
		fmt.Fprintf(os.Stdout, "Jenkins Job %s does not exist, creating...\n", buildTemplate.Name)
		// 创建新的 Jenkins Job
		jobConfig := s.generateJobConfig(buildTemplate, task.GitRef, repo.RepoURL, task.ImageTag)
		if err := s.jenkins.CreateJob(buildTemplate.Name, jobConfig); err != nil {
			return nil, fmt.Errorf("failed to create job: %v", err)
		}
	}

	params := map[string]string{
		"TARGET_BRANCH": task.GitRef,
		"Repo_URL":      repo.RepoURL,
		"Tag":           task.ImageTag,
	}

	if err := s.jenkins.Authenticate(); err != nil {
		return nil, fmt.Errorf("Jenkins authentication failed: %v", err)
	}
	fmt.Println("开始触发Jenkins构建")

	return s.jenkins.BuildJob(buildTemplate.Name, params)
}

// waitForJenkinsBuild 等待Jenkins构建完成
// waitForJenkinsBuild 轮询 Jenkins 构建结果。
// taskID 用于检查用户是否取消了任务——构建可能要跑几分钟，取消必须能及时生效。
func (s *DeployService) waitForJenkinsBuild(ctx context.Context, taskID uint, jobName string, buildNumber int) bool {
	timeout := time.After(10 * time.Minute)
	ticker := time.NewTicker(10 * time.Second)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return false
		case <-timeout:
			return false
		case <-ticker.C:
			if s.cancelled(taskID) {
				return false
			}
			status, err := s.jenkins.GetBuildStatus(jobName, buildNumber)
			if err != nil {
				log.S().Infof("Error getting build status: %v", err)
				continue
			}

			if status.IsComplete() {
				return status.IsSuccess()
			}
		}
	}
}

// verifyImageInHarbor 验证Harbor中的镜像，返回 (是否找到目标 tag, 查询错误)。
//
// 语义必须拆成两段（C11）：err != nil 表示「Harbor 查不了」，此时无法判定镜像是否存在，
// 调用方不能把它当成「镜像未推送」；只有 err == nil && found == false 才是真的没推。
func (s *DeployService) verifyImageInHarbor(project, imageName, tag string) (bool, error) {
	// 查询Harbor确认镜像已推送
	tags, err := s.harbor.GetImageTags(project, imageName)
	if err != nil {
		return false, err
	}

	for _, harborTag := range tags {
		if harborTag.Name == tag {
			return true, nil
		}
	}
	return false, nil
}

// harborVerifyFailureMessage 把 Harbor 查询错误翻译成任务消息（会进日志，也会作为 Asynq 的重试错误）。
// 上游错误自带 status，必须原样带上：401/403/5xx 是「查不了」，404 才是「镜像真没推」。
func harborVerifyFailureMessage(project, imageName, tag string, err error) string {
	ref := fmt.Sprintf("%s/%s:%s", project, imageName, tag)
	if core.IsHarborNotFound(err) {
		return fmt.Sprintf("Harbor镜像验证失败: %s 在 Harbor 中不存在（404），判定为镜像未推送: %v", ref, err)
	}
	return fmt.Sprintf("Harbor镜像验证失败: 调用 Harbor 接口异常（%s 鉴权失败或服务不可用），无法确认镜像是否推送，请检查 Harbor 凭证/服务状态: %v", ref, err)
}

// deployToK8s 部署到K8s集群
func (s *DeployService) deployToK8s(task *model.DeployTask) error {

	// 2. 根据环境配置获取集群信息（假设环境表中有集群ID字段）
	// 如果环境表没有直接关联集群，需要通过其他方式获取
	var cluster model.K8SCluster
	if err := s.db.First(&cluster, task.K8sClusterID).Error; err != nil {
		return fmt.Errorf("failed to get k8s cluster: %v", err)
	}

	// 3. 创建K8s客户端
	clientset, err := s.getK8sClientByCluster(cluster)
	if err != nil {
		return err
	}

	// 4. 解析仓库并拿到部署模板
	repo, err := s.repoForTaskWithDeploymentTemplates(task)
	if err != nil {
		return err
	}

	// 5. 选部署模板：优先部署配置，其次仓库第一个
	deploymentTemplate, err := s.deploymentTemplateForTask(task, repo)
	if err != nil {
		return err
	}

	// 6. 解析模板内容并进行参数替换
	renderedYAML := s.renderTemplate(deploymentTemplate.Content, task)

	// 7. 解析YAML并创建K8s资源
	dyn, dynErr := s.getDynamicClientByCluster(cluster)
	if dynErr != nil {
		log.S().Warnf("Task %d: dynamic client 初始化失败（StatefulSet/CronJob 等资源将无法应用）: %v", task.ID, dynErr)
	}

	targets, err := s.applyYAMLResources(clientset, dyn, renderedYAML, task)
	if err != nil {
		return err
	}

	// 8. 等 Pod 真正就绪：apply 成功只代表对象提交了，Pod 可能还在拉镜像/崩溃重启
	ctx, cancel := context.WithTimeout(context.Background(), rolloutTimeout())
	defer cancel()

	// 就绪过程中的进度写进 message：任务停在 DEPLOYING 时用户能看出还在等，不是卡死
	var app model.Application
	_ = s.db.First(&app, task.ProjectID).Error

	// 发布策略来自「应用 × 环境」的部署配置，默认全关
	cfg := s.deployConfigFor(task.ProjectID, task.EnvID)
	allPods := cfg != nil && cfg.HealthCheckAllPods

	lastProgressAt := time.Time{}
	progress := func(msg string) {
		if time.Since(lastProgressAt) < 10*time.Second {
			return // 别每 5 秒写一次库
		}
		lastProgressAt = time.Now()
		s.updateTaskMessage(task.ID, msg)
	}

	summaries := make([]string, 0, len(targets))
	for _, t := range targets {
		summary, err := s.waitForRollout(ctx, clientset, t.Namespace, t.Name, rolloutTimeout(), progress, func() bool { return s.cancelled(task.ID) })
		if err != nil {
			return err
		}

		// 9. Pod Ready 之后再探一次应用自身的健康检查（readiness 不代表应用真能用）
		dep, getErr := clientset.AppsV1().Deployments(t.Namespace).Get(ctx, t.Name, metav1.GetOptions{})
		if getErr == nil {
			health, herr := s.checkApplicationHealth(ctx, clientset, t.Namespace, dep, healthCheckSpec{
				Type:           app.HealthCheckType,
				URL:            app.HealthCheckURL,
				ExpectedStatus: app.HealthCheckExpectedStatus,
				BodyContains:   app.HealthCheckBodyContains,
				Headers:        app.HealthCheckHeaders,
				AllPods:        allPods,
			}, int(app.ListenPort))
			if herr != nil {
				return herr
			}
			if health != "" {
				summary = summary + "，" + health
			}
		}
		summaries = append(summaries, summary)
	}
	if len(summaries) > 0 {
		task.Message = strings.Join(summaries, "；")
	}
	return nil
}

// getDynamicClientByCluster 动态客户端（apply StatefulSet/CronJob/Ingress 这类资源用）
func (s *DeployService) getDynamicClientByCluster(cluster model.K8SCluster) (dynamic.Interface, error) {
	return core.NewDynamicClientFromClusterConfig(
		cluster.ApiServer, cluster.CaCert, cluster.ClientCert, cluster.ClientKey,
		cluster.Token, cluster.SkipVerify,
	)
}

// getK8sClientByCluster 根据集群信息创建K8s客户端
func (s *DeployService) getK8sClientByCluster(cluster model.K8SCluster) (*kubernetes.Clientset, error) {
	// 使用core包中的方法创建客户端
	return core.NewK8sClientFromClusterConfig(
		cluster.ApiServer,
		cluster.CaCert,
		cluster.ClientCert,
		cluster.ClientKey,
		cluster.Token,
		cluster.SkipVerify,
	)
}

// renderTemplate 渲染部署模板
func (s *DeployService) renderTemplate(templateContent string, task *model.DeployTask) string {
	// 获取项目相关信息
	var projectName string
	if repo, err := s.repoForTask(task); err == nil {
		projectName = repo.EName
	} else {
		projectName = fmt.Sprintf("calc-api-project-%d", task.ProjectID)
	}

	// 先处理换行符，再替换占位符
	rendered := templateContent

	// 多步骤处理换行符
	rendered = strings.ReplaceAll(rendered, "\\n", "\n")
	rendered = strings.ReplaceAll(rendered, "\r\n", "\n")
	rendered = strings.ReplaceAll(rendered, "\r", "\n")

	// 替换模板中的占位符，保持YAML格式
	rendered = strings.ReplaceAll(rendered, "{{IMAGE_TAG}}", task.ImageTag)
	rendered = strings.ReplaceAll(rendered, "{{NAMESPACE}}", task.K8sNamespace)
	rendered = strings.ReplaceAll(rendered, "{{PROJECT_NAME}}", projectName)
	rendered = strings.ReplaceAll(rendered, "{{ENV_NAME}}", fmt.Sprintf("env-%d", task.EnvID))

	return rendered
}

// applyYAMLResources 应用YAML资源到K8s集群
func (s *DeployService) applyYAMLResources(clientset *kubernetes.Clientset, dyn dynamic.Interface, yamlContent string, task *model.DeployTask) ([]deploymentTarget, error) {
	processedContent := strings.ReplaceAll(yamlContent, "\\n", "\n")
	processedContent = strings.ReplaceAll(processedContent, "\r\n", "\n")
	processedContent = strings.ReplaceAll(processedContent, "\r", "\n")

	documents := strings.Split(processedContent, "---")

	// 记录这次实际动了哪些资源：用户问「这次发了什么」时，只给一个 SUCCESS 不够
	changes := make([]ResourceChange, 0, len(documents))
	applied := make([]deploymentTarget, 0, 1)

	for _, doc := range documents {
		doc = strings.TrimSpace(doc)
		if doc == "" {
			continue
		}

		var rawObj map[string]interface{}
		if err := yaml.Unmarshal([]byte(doc), &rawObj); err != nil {
			return nil, fmt.Errorf("YAML 格式错误: %v", err)
		}

		// ✅ 关键：在这里统一转换所有 key
		rawObj = s.convertMapToStringKey(rawObj).(map[string]interface{})
		// yaml.v2 会把端口之类的数字解析成 int，而 k8s 的 DeepCopyJSONValue 只认 int64/float64，
		// 带着 int 往下走会在 apply/深拷贝时 panic。过一次 JSON 往返把类型收敛成 JSON 原生类型。
		rawObj = toJSONCompatibleMap(rawObj)

		kind := s.safeExtractValue(rawObj, "kind")
		if kind == "" {
			return nil, fmt.Errorf("资源缺少必要字段 (Kind: %s)", kind)
		}

		obj := &unstructured.Unstructured{Object: rawObj}

		switch kind {
		case "Namespace":
			name := s.extractValueFromMetadata(rawObj, "name")
			if err := s.applyNamespace(clientset, name); err != nil {
				return applied, err
			}
			log.S().Infof("Applied Namespace: %s", name)
		case "ConfigMap":
			name := s.extractValueFromMetadata(rawObj, "name")
			ns := s.extractValueFromMetadata(rawObj, "namespace")
			ns = nsOrDefault(ns, task)
			var before map[string]string
			if old, err := clientset.CoreV1().ConfigMaps(ns).Get(context.TODO(), name, metav1.GetOptions{}); err == nil {
				before = old.Data
			}
			after, _, _ := unstructured.NestedStringMap(obj.Object, "data")
			if err := s.applyConfigMap(name, ns, clientset, obj); err != nil {
				return applied, err
			}
			cmAction := "updated"
			if before == nil {
				cmAction = "created"
			}
			changes = append(changes, ResourceChange{
				Kind: "ConfigMap", Namespace: ns, Name: name, Action: cmAction,
				Before: "", After: configMapDiff(before, after),
			})
			log.S().Infof("Applied ConfigMap: %s/%s", ns, name)
		case "Deployment":
			ns := s.extractValueFromMetadata(rawObj, "namespace")
			ns = nsOrDefault(ns, task)
			name := s.extractValueFromMetadata(rawObj, "name")
			afterImage := deploymentImageFrom(obj)
			beforeImage, exists := snapshotDeployment(clientset, ns, name)

			if err := s.applyDeployment(clientset, obj, task); err != nil {
				return applied, err
			}
			action := "created"
			if exists {
				action = "updated"
			}
			changes = append(changes, ResourceChange{
				Kind: "Deployment", Namespace: ns, Name: name,
				Action: action, Before: beforeImage, After: afterImage,
			})
			applied = append(applied, deploymentTarget{Namespace: ns, Name: name})
			log.S().Infof("Applied Deployment %s/%s (%s → %s)", ns, name, beforeImage, afterImage)
		case "Service":
			ns := s.extractValueFromMetadata(rawObj, "namespace")
			ns = nsOrDefault(ns, task)
			name := s.extractValueFromMetadata(rawObj, "name")
			var beforeSvc *corev1.Service
			if old, err := clientset.CoreV1().Services(ns).Get(context.TODO(), name, metav1.GetOptions{}); err == nil {
				beforeSvc = old
			}
			if err := s.applyService(clientset, obj); err != nil {
				return applied, err
			}
			afterSvc, _ := clientset.CoreV1().Services(ns).Get(context.TODO(), name, metav1.GetOptions{})
			svcAction := "updated"
			if beforeSvc == nil {
				svcAction = "created"
			}
			changes = append(changes, ResourceChange{
				Kind: "Service", Namespace: ns, Name: name, Action: svcAction,
				Before: serviceSummary(beforeSvc), After: serviceSummary(afterSvc),
			})
			log.S().Infof("Applied Service %s/%s", ns, name)
		default:
			ns := s.extractValueFromMetadata(rawObj, "namespace")
			ns = nsOrDefault(ns, task)
			name := s.extractValueFromMetadata(rawObj, "name")
			if dyn == nil {
				return applied, fmt.Errorf("资源 %s 需要 dynamic client，但当前未初始化", kind)
			}
			if err := s.applyUnstructured(dyn, obj, false); err != nil {
				return applied, err
			}
			changes = append(changes, ResourceChange{
				Kind: kind, Namespace: ns, Name: name, Action: "applied",
			})
			logApplied(kind, ns, name)
		}
	}

	s.recordTaskChanges(task, changes)
	return applied, nil
}

// toJSONCompatibleMap 把任意 YAML 结构收敛成 JSON 原生类型（map[string]interface{} / []interface{} /
// float64 / string / bool / nil）。k8s 的 unstructured 深拷贝只认这些类型。
func toJSONCompatibleMap(in map[string]interface{}) map[string]interface{} {
	b, err := json.Marshal(in)
	if err != nil {
		return in
	}
	var out map[string]interface{}
	if err := json.Unmarshal(b, &out); err != nil {
		return in
	}
	return out
}

// convertMapToStringKey 递归将所有 map 的 interface{} key 转为 string
func (s *DeployService) convertMapToStringKey(input interface{}) interface{} {
	switch v := input.(type) {
	case map[interface{}]interface{}:
		// 关键：处理 interface{} key 的 map
		m := make(map[string]interface{}, len(v))
		for key, val := range v {
			// 强制转换 key 为 string
			m[fmt.Sprintf("%v", key)] = s.convertMapToStringKey(val)
		}
		return m
	case map[string]interface{}:
		// 已经是 string key，继续递归处理值
		m := make(map[string]interface{}, len(v))
		for key, val := range v {
			m[key] = s.convertMapToStringKey(val)
		}
		return m
	case []interface{}:
		// 处理数组中的元素
		for i, item := range v {
			v[i] = s.convertMapToStringKey(item)
		}
		return v
	default:
		return v
	}
}

// safeExtractValue 安全地从 map 中提取值，处理各种可能的数据类型
func (s *DeployService) safeExtractValue(obj map[string]interface{}, key string) string {
	if val, exists := obj[key]; exists && val != nil {
		switch v := val.(type) {
		case string:
			return strings.TrimSpace(v)
		case int:
			return fmt.Sprintf("%d", v)
		case int64:
			return fmt.Sprintf("%d", v)
		case float64:
			// 检查是否为整数
			if v == float64(int64(v)) {
				return fmt.Sprintf("%.0f", v)
			}
			return fmt.Sprintf("%g", v)
		case float32:
			if float64(v) == float64(int64(v)) {
				return fmt.Sprintf("%.0f", float64(v))
			}
			return fmt.Sprintf("%g", float64(v))
		case bool:
			return fmt.Sprintf("%t", v)
		case nil:
			return ""
		default:
			return fmt.Sprintf("%v", v)
		}
	}
	return ""
}

// extractValueFromMetadata 从 metadata 中提取指定键的值，处理各种可能的格式
func (s *DeployService) extractValueFromMetadata(rawObj map[string]interface{}, key string) string {
	if metadata, exists := rawObj["metadata"]; exists && metadata != nil {
		fmt.Println("metadata:", metadata)
		switch v := metadata.(type) {
		case map[string]interface{}:
			// 正常情况：metadata 是一个 map
			return s.safeExtractValue(v, key)
		case map[interface{}]interface{}:
			// 特殊情况：metadata 是 map[interface{}]interface{} 类型
			for metaKey, value := range v {
				if keyStr, ok := metaKey.(string); ok && keyStr == key {
					// 找到了指定的键，将其值转换为字符串
					switch val := value.(type) {
					case string:
						return val
					case int:
						return fmt.Sprintf("%d", val)
					case float64:
						if val == float64(int64(val)) {
							return fmt.Sprintf("%.0f", val)
						}
						return fmt.Sprintf("%g", val)
					default:
						return fmt.Sprintf("%v", val)
					}
				}
			}
			return ""
		case []interface{}:
			// 异常情况：metadata 是一个数组，尝试从中找到指定键
			for _, item := range v {
				if itemMap, ok := item.(map[string]interface{}); ok {
					if _, exists := itemMap[key]; exists {
						return s.safeExtractValue(itemMap, key)
					}
				}
			}
			return ""
		case string:
			// 如果 metadata 被错误地解析为字符串，尝试再次解析
			var parsedMetadata map[string]interface{}
			if err := yaml.Unmarshal([]byte(v), &parsedMetadata); err == nil {
				return s.safeExtractValue(parsedMetadata, key)
			}
			return ""
		default:
			log.S().Infof("metadata 不是期望的类型: %T", v)
			return ""
		}
	}
	return ""
}

// applyNamespace 创建或更新Namespace
func (s *DeployService) applyNamespace(clientset *kubernetes.Clientset, nsName string) error {
	// 检查Namespace是否存在
	_, err := clientset.CoreV1().Namespaces().Get(context.TODO(), nsName, metav1.GetOptions{})
	if err != nil {
		if errors.IsNotFound(err) {
			// 创建Namespace
			_, err = clientset.CoreV1().Namespaces().Create(context.TODO(), &corev1.Namespace{
				ObjectMeta: metav1.ObjectMeta{
					Name: nsName,
				},
			}, metav1.CreateOptions{})
			if err != nil {
				return fmt.Errorf("failed to create namespace %s: %v", nsName, err)
			}
			log.S().Infof("Created namespace: %s", nsName)
			return nil
		}
		// 其他错误，如权限不足等
		return fmt.Errorf("failed to get namespace %s: %v", nsName, err)
	}

	// Namespace 已存在，记录日志并跳过
	log.S().Infof("Namespace %s already exists, skipping creation", nsName)
	return nil
}

// applyConfigMap 使用 Server-Side Apply 创建或更新 ConfigMap
func (s *DeployService) applyConfigMap(name string, ns string, clientset *kubernetes.Clientset, obj *unstructured.Unstructured) error {

	// ✅ 步骤1：安全转换
	configMap := &corev1.ConfigMap{}
	if err := runtime.DefaultUnstructuredConverter.FromUnstructured(obj.UnstructuredContent(), configMap); err != nil {
		log.S().Errorf("Failed to convert unstructured object to ConfigMap: %v", err)
		return fmt.Errorf("failed to convert unstructured object to ConfigMap: %v", err)
	}

	// ✅ 步骤2：确保 namespace 和 name 正确
	if configMap.Namespace == "" {
		configMap.Namespace = ns
	}
	if configMap.Name == "" {
		configMap.Name = name
	}

	// ✅ 步骤4：应用资源
	applyConfig := corev1apply.ConfigMap(configMap.Name, configMap.Namespace).
		WithData(configMap.Data).
		WithBinaryData(configMap.BinaryData)

	_, err := clientset.CoreV1().ConfigMaps(configMap.Namespace).Apply(context.TODO(), applyConfig, metav1.ApplyOptions{
		FieldManager: "zebra-cicd-controller",
		Force:        true,
	})
	if err != nil {
		return fmt.Errorf("failed to apply ConfigMap %s in namespace %s: %v", configMap.Name, configMap.Namespace, err)
	}

	log.S().Infof("Applied ConfigMap: %s in namespace: %s", configMap.Name, configMap.Namespace)
	return nil
}

// applyService 创建或更新Service
func (s *DeployService) applyService(clientset *kubernetes.Clientset, obj *unstructured.Unstructured) error {
	service := &corev1.Service{}
	if err := runtime.DefaultUnstructuredConverter.FromUnstructured(obj.UnstructuredContent(), service); err != nil {
		return err
	}

	// 使用 Server-Side Apply
	applyConfig := corev1apply.Service(service.Name, service.Namespace).
		WithSpec(corev1apply.ServiceSpec().
			WithPorts(lo.Map(service.Spec.Ports, func(p corev1.ServicePort, _ int) *corev1apply.ServicePortApplyConfiguration {
				return corev1apply.ServicePort().WithPort(p.Port).WithTargetPort(p.TargetPort)
			})...). // 注意这里的 ...
			WithSelector(service.Spec.Selector))

	_, err := clientset.CoreV1().Services(service.Namespace).Apply(context.TODO(), applyConfig, metav1.ApplyOptions{
		FieldManager: "zebra-cicd-controller",
		Force:        true,
	})
	return err
}

// replaceImageTag 只为镜像引用换 tag，保留 registry 端口与 digest 的语义。
//
// 原来的写法是 strings.Split(image, ":")[0] + ":" + tag，把三个东西全弄坏了：
//   - 带端口的 registry：registry:5000/zebra/api:1.0 -> registry:20241104
//   - digest 引用：        api@sha256:deadbeef      -> api@sha256:20241104
//   - 无 tag 的镜像：      api                      -> api:tag（这条是唯一正确的）
//
// 判定规则：只有「最后一个 / 之后」的冒号才是 tag 分隔符；@ 之后一律是 digest，先剥掉。
func replaceImageTag(image, tag string) string {
	name := image
	if i := strings.Index(name, "@"); i >= 0 {
		name = name[:i] // 去掉 digest
	}
	if i := strings.LastIndex(name, ":"); i > strings.LastIndex(name, "/") {
		name = name[:i] // 去掉旧 tag（冒号必须在最后一段才算 tag）
	}
	return name + ":" + tag
}

// replaceImageDigest 把镜像引用换成 repo@sha256:... 形式。
// 镜像名里可能有端口（registry:5000/zebra/api），所以只处理「最后一个 / 之后」的部分，
// 同时剥掉已有的 tag 与 digest。
func replaceImageDigest(image, digest string) string {
	name := image
	if i := strings.Index(name, "@"); i >= 0 {
		name = name[:i]
	}
	if i := strings.LastIndex(name, ":"); i > strings.LastIndex(name, "/") {
		name = name[:i]
	}
	return name + "@" + digest
}

// applyDeployment 使用 Server-Side Apply 部署 Deployment
// applyDeployment 正常提交（保留原签名，调用点不用改）
func (s *DeployService) applyDeployment(clientset *kubernetes.Clientset, obj *unstructured.Unstructured, task *model.DeployTask) error {
	_, err := s.applyDeploymentWithMode(clientset, obj, task, false)
	return err
}

// applyDeploymentWithMode 提交 Deployment；dryRun=true 时走服务端 dry-run：
// API Server 会完整校验（命名空间、selector、字段合法性），但不落库。
// 发布前预览用的就是这条路径，避免"预览结果和真实提交行为不一致"。
func (s *DeployService) applyDeploymentWithMode(clientset *kubernetes.Clientset, obj *unstructured.Unstructured, task *model.DeployTask, dryRun bool) (*appsv1.Deployment, error) {
	// 转换为 Deployment 对象
	deployment := &appsv1.Deployment{}
	if err := runtime.DefaultUnstructuredConverter.FromUnstructured(obj.UnstructuredContent(), deployment); err != nil {
		return nil, fmt.Errorf("failed to convert unstructured object to Deployment: %v", err)
	}

	// 模板里没写 spec.selector 时，k8s 侧本来就无法创建 Deployment；
	// 原实现直接解引用 deployment.Spec.Selector 会 nil pointer panic，把模板错误变成进程崩溃。
	// 这里提前拒绝并给出可定位的错误（任务状态会落成 FAILED + 明确的失败原因）。
	if deployment.Spec.Selector == nil {
		return nil, fmt.Errorf("Deployment %s/%s 模板缺少 spec.selector：Deployment 必须显式声明选择器（matchLabels 或 matchExpressions）",
			deployment.Namespace, deployment.Name)
	}

	// 更新镜像：按 tag 下发（人一眼能看出是哪次构建的版本）。
	//
	// 曾经改成按 digest 下发（repo@sha256:…），一致性最好，但可读性差：
	// 镜像串里没有构建时间，排障时看不出「这跑的是哪一版」。
	// 现在的做法是：**用 tag 下发，同时把 digest 记进注解与任务记录**——
	// 看的是 tag，核对用的是 digest，两者都不丢。
	for i := range deployment.Spec.Template.Spec.Containers {
		container := &deployment.Spec.Template.Spec.Containers[i]
		if task.ImageTag != "" {
			container.Image = replaceImageTag(container.Image, task.ImageTag)
		} else if task.ImageDigest != "" {
			container.Image = replaceImageDigest(container.Image, task.ImageDigest)
		}
	}

	var replicas int32
	if deployment.Spec.Replicas != nil {
		replicas = *deployment.Spec.Replicas
	} else {
		replicas = 1 // 默认副本数为 1
	}

	// 使用 lo.Map 并将结果转换为指针类型切片
	matchExpressions := lo.Map(deployment.Spec.Selector.MatchExpressions,
		func(expr metav1.LabelSelectorRequirement, index int) *metav1apply.LabelSelectorRequirementApplyConfiguration {
			return metav1apply.LabelSelectorRequirement().
				WithKey(expr.Key).
				WithOperator(expr.Operator).
				WithValues(expr.Values...)
		})

	selector := metav1apply.LabelSelector().
		WithMatchLabels(deployment.Spec.Selector.MatchLabels).
		WithMatchExpressions(matchExpressions...) // 直接传递指针切片

	containers := lo.Map(deployment.Spec.Template.Spec.Containers,
		func(c corev1.Container, index int) *corev1apply.ContainerApplyConfiguration {
			ports := lo.Map(c.Ports, func(p corev1.ContainerPort, index int) *corev1apply.ContainerPortApplyConfiguration {
				return corev1apply.ContainerPort().WithContainerPort(p.ContainerPort)
			})

			// envFrom 有两个来源：configMapRef 和 secretRef，二者互斥。
			// 原实现无条件解引用 e.ConfigMapRef，遇到 secretRef 直接 nil pointer panic。
			envFrom := make([]*corev1apply.EnvFromSourceApplyConfiguration, 0, len(c.EnvFrom))
			for _, e := range c.EnvFrom {
				switch {
				case e.ConfigMapRef != nil:
					optional := false
					if e.ConfigMapRef.Optional != nil {
						optional = *e.ConfigMapRef.Optional
					}
					envFrom = append(envFrom, corev1apply.EnvFromSource().
						WithConfigMapRef(corev1apply.ConfigMapEnvSource().
							WithName(e.ConfigMapRef.Name).
							WithOptional(optional)))
				case e.SecretRef != nil:
					optional := false
					if e.SecretRef.Optional != nil {
						optional = *e.SecretRef.Optional
					}
					envFrom = append(envFrom, corev1apply.EnvFromSource().
						WithSecretRef(corev1apply.SecretEnvSource().
							WithName(e.SecretRef.Name).
							WithOptional(optional)))
				default:
					// 两个 ref 都为 nil 是非法声明，跳过而不是 panic
					continue
				}
			}

			return corev1apply.Container().
				WithName(c.Name).
				WithImage(c.Image).
				WithPorts(ports...).
				WithEnvFrom(envFrom...)
		})

	// 按 digest 部署后，镜像引用里不再有构建时间戳，光看 repo@sha256:… 不知道是什么时候构建的。
	// 把 tag / digest / 部署时间写进 Pod 模板注解：注解会带到 Pod 上，
	// kubectl describe pod、平台的 Pod 列表都能看到，信息不丢。
	templateAnnotations := map[string]string{}
	for k, v := range deployment.Spec.Template.Annotations {
		templateAnnotations[k] = v
	}
	if task.ImageTag != "" {
		templateAnnotations["zebraops.io/image-tag"] = task.ImageTag
	}
	if task.ImageDigest != "" {
		templateAnnotations["zebraops.io/image-digest"] = task.ImageDigest
	}
	templateAnnotations["zebraops.io/deployed-at"] = time.Now().Format(time.RFC3339)
	if task.ID > 0 {
		templateAnnotations["zebraops.io/deploy-task"] = strconv.Itoa(int(task.ID))
	}

	applyConfig := appsv1apply.Deployment(deployment.Name, deployment.Namespace).
		WithSpec(appsv1apply.DeploymentSpec().
			WithReplicas(replicas).
			WithSelector(selector).
			WithTemplate(corev1apply.PodTemplateSpec().
				WithLabels(deployment.Spec.Template.Labels).
				WithAnnotations(templateAnnotations).
				WithSpec(corev1apply.PodSpec().
					WithContainers(containers...), // 直接传递指针切片
				),
			),
		)

	// 使用 Server-Side Apply 提交资源（dryRun 时 API Server 只校验不落库）
	opts := metav1.ApplyOptions{
		FieldManager: "zebra-cicd-controller", // 设置字段管理者
		Force:        true,                    // 强制覆盖冲突字段
	}
	if dryRun {
		opts.DryRun = []string{metav1.DryRunAll}
	}
	result, err := clientset.AppsV1().Deployments(deployment.Namespace).Apply(context.TODO(), applyConfig, opts)
	if err != nil {
		return nil, fmt.Errorf("failed to apply Deployment %s in namespace %s: %v", deployment.Name, deployment.Namespace, err)
	}

	if !dryRun {
		log.S().Infof("Applied Deployment: %s in namespace: %s", deployment.Name, deployment.Namespace)
	}
	return result, nil
}

// updateTaskStatusOk 与 updateTaskStatus 相同，但把「迁移是否真的写成」返回给调用方。
// 用于那些「只该发生一次」的副作用（例如失败后自动回滚）：状态已被别人改成 FAILED 时
// 返回 false，避免 Asynq 重试/并发把回滚触发多次。
func (s *DeployService) updateTaskStatusOk(taskID uint, status, message string) bool {
	from := s.currentTaskStatus(taskID)
	return s.applyTaskStatus(taskID, from, status, message)
}

// updateTaskMessage 只更新任务说明，不动状态。
// 用于「部署中」这类长期阶段把进度写出来（任务停在 DEPLOYING 时用户能看出还在推进）。
func (s *DeployService) updateTaskMessage(taskID uint, msg string) {
	if err := s.db.Model(&model.DeployTask{}).Where("id = ?", taskID).
		Update("message", msg).Error; err != nil {
		log.S().Warnf("Task %d: 更新进度说明失败: %v", taskID, err)
	}
}

// updateTaskStatus 更新任务状态（状态机的唯一写入口）。
// 写库前先读取当前状态并校验迁移（见 task_status.go）；非法迁移只记错误、不落库，
// 避免出现「SUCCESS 之后被改回 BUILDING」这类脏状态。
func (s *DeployService) updateTaskStatus(taskID uint, status, message string) {
	from := s.currentTaskStatus(taskID)
	s.applyTaskStatus(taskID, from, status, message)
}

// currentTaskStatus 尽力读取任务当前状态。读取失败返回空串，
// 空串在 validateTaskStatusTransition 中按宽松策略放行（不能因为读不到就把流水线卡死）。
func (s *DeployService) currentTaskStatus(taskID uint) string {
	var t model.DeployTask
	if err := s.db.Select("status").First(&t, taskID).Error; err != nil {
		log.S().Warnf("Task %d: 读取当前状态失败，跳过状态迁移校验: %v", taskID, err)
		return ""
	}
	return t.Status
}

// applyTaskStatus 校验 from -> status 迁移并落库，返回是否写入。
//
// C12：校验与写入必须是同一次条件更新。原来「先 SELECT 再 UPDATE ... WHERE id=?」是两条语句，
// 并发 worker / Asynq 重试窗口里可能读到旧状态并通过校验，随后覆盖掉别人刚写好的状态。
// 现在把 from 作为 UPDATE 的额外条件（WHERE id=? AND status=?），受影响行数为 0 就说明
// 库里的状态已经变了，本次迁移按拒绝处理（只记日志，不覆盖）。
// 保留宽松策略：from 为空（读不到当前状态）时退化为按 id 更新，不因为读失败卡死流水线。
func (s *DeployService) applyTaskStatus(taskID uint, from, status, message string) bool {
	if err := validateTaskStatusTransition(from, status); err != nil {
		log.S().Errorf("Task %d: 拒绝更新状态 (%s): %v", taskID, message, err)
		return false
	}

	now := time.Now()
	updates := map[string]interface{}{
		"status":     status,
		"updated_at": now,
		// C13：失败原因必须落库。之前只写日志，页面上只有一个「失败」，
		// 用户不知道是 Jenkins 挂了、Harbor 401 还是 K8s 拒绝。
		"message": message,
	}

	// 开始时间只在「第一次真正开干」时写：PENDING -> BUILDING。
	// 之前 StartedAt 从来没被赋值，列表里显示 0001-01-01，
	// 用户没法判断这条任务是刚建的还是挂了半小时。
	if status == TaskStatusBuilding && from == TaskStatusPending {
		updates["started_at"] = now
	}

	if status == TaskStatusSuccess || status == TaskStatusFailed {
		updates["finished_at"] = now
	} else {
		// 回到「进行中」说明这是 Asynq 重试后的再次执行：上次失败写下的结束时间必须清掉，
		// 否则页面上会出现「状态=构建中、结束时间却有值」这种自相矛盾的行。
		updates["finished_at"] = nil
	}

	query := s.db.Model(&model.DeployTask{})
	if from != "" {
		// 条件更新：只有当库里的状态仍然是校验时看到的 from，才允许写入。
		query = query.Where("id = ? AND status = ?", taskID, from)
	} else {
		// 读不到当前状态：保留宽松策略，只按主键更新。
		query = query.Where("id = ?", taskID)
	}

	res := query.Updates(updates)
	if res.Error != nil {
		log.S().Errorf("Task %d: 状态更新失败 (%s): %v", taskID, message, res.Error)
		return false
	}
	if res.RowsAffected == 0 {
		log.S().Errorf("Task %d: 条件更新未命中（期望当前状态 %q），视为迁移被拒，可能是并发修改或已被其他 worker 推进: %s",
			taskID, from, message)
		return false
	}

	log.S().Infof("Task %d: %s -> %s - %s", taskID, from, status, message)

	// 批量发布：一条任务到终态后，决定「发下一个」还是「把后面的全部取消」。
	// 放 goroutine 里跑：推进失败不能影响状态迁移本身，也不能让 worker 卡在这里。
	if status == TaskStatusSuccess || status == TaskStatusFailed || status == TaskStatusCancelled {
		go s.advanceBatchTask(taskID)
	}

	// 同一事务里补一条时间线事件。事件写失败不影响主流程（状态已经推进了），
	// 但要留日志——否则详情页会缺一段，而没人知道为什么。
	//
	// 这里用显式 INSERT 而不是 db.Create：gorm 在 Postgres 下会走
	// `INSERT ... RETURNING id`（QueryRowContext），而 from/to 又是 SQL 保留字，
	// 显式写列名 + 加引号更清楚，也便于测试里断言这条语句确实执行了。
	if err := s.db.Exec(
		`INSERT INTO deploy_task_events (task_id, "from", "to", message, created_at) VALUES (?, ?, ?, ?, ?)`,
		taskID, from, status, message, now,
	).Error; err != nil {
		log.S().Errorf("Task %d: 写入状态事件失败（状态已更新为 %s）: %v", taskID, status, err)
	}
	return true
}

// GetTask 根据ID获取部署任务
func (s *DeployService) GetTask(id uint) (*model.DeployTask, error) {
	var t model.DeployTask
	if err := s.db.First(&t, id).Error; err != nil {
		return nil, err
	}
	return &t, nil
}

func (s *DeployService) generateJobConfig(template *model.BuildTemplate, targetBranch, repoURL, tag string) string {
	// 替换换行符并转义反斜杠
	pipelineContent := strings.ReplaceAll(template.Pipeline, "\\n", "\n")
	pipelineContent = strings.ReplaceAll(pipelineContent, "\r\n", "\n")
	pipelineContent = strings.ReplaceAll(pipelineContent, "\\", "")
	pipelineContent = strings.ReplaceAll(pipelineContent, "\r", "\n")

	// ✅ 对 Groovy 脚本进行 CDATA 转义
	escapedPipeline := escapeXMLContent(pipelineContent)

	// ✅ 核心修复：添加参数定义
	config := fmt.Sprintf(`<?xml version='1.1' encoding='UTF-8'?>
<flow-definition plugin="workflow-job@2.40">
	<description>Generated by Zebra CI/CD for %s</description>
	<keepDependencies>false</keepDependencies>
	<properties>
		<!-- ✅ 参数定义：定义 TARGET_BRANCH, Repo_URL, Tag 三个参数 -->
		<hudson.model.ParametersDefinitionProperty>
			<parameterDefinitions>
				<hudson.model.StringParameterDefinition>
					<name>TARGET_BRANCH</name>
					<description>Target git branch</description>
					<defaultValue>%s</defaultValue>
					<trim>false</trim>
				</hudson.model.StringParameterDefinition>
				<hudson.model.StringParameterDefinition>
					<name>Repo_URL</name>
					<description>Git repository URL</description>
					<defaultValue>%s</defaultValue>
					<trim>false</trim>
				</hudson.model.StringParameterDefinition>
				<hudson.model.StringParameterDefinition>
					<name>Tag</name>
					<description>Image tag/version</description>
					<defaultValue>%s</defaultValue>
					<trim>false</trim>
				</hudson.model.StringParameterDefinition>
			</parameterDefinitions>
		</hudson.model.ParametersDefinitionProperty>
		<jenkins.model.BuildDiscarderProperty>
			<strategy class="hudson.tasks.LogRotator">
				<daysToKeep>-1</daysToKeep>
				<numToKeep>10</numToKeep>
				<artifactDaysToKeep>-1</artifactDaysToKeep>
				<artifactNumToKeep>-1</artifactNumToKeep>
			</strategy>
		</jenkins.model.BuildDiscarderProperty>
		<org.jenkinsci.plugins.workflow.job.properties.PipelineTriggersJobProperty>
			<triggers/>
		</org.jenkinsci.plugins.workflow.job.properties.PipelineTriggersJobProperty>
	</properties>
	<definition class="org.jenkinsci.plugins.workflow.cps.CpsFlowDefinition" plugin="workflow-cps@2.87">
		<script><![CDATA[%s]]></script>
		<sandbox>true</sandbox>
	</definition>
	<triggers/>
	<disabled>false</disabled>
</flow-definition>`,
		escapeXMLText(template.Name), // description：模板/应用名
		escapeXMLText(targetBranch),  // TARGET_BRANCH 默认值
		escapeXMLText(repoURL),       // Repo_URL 默认值
		escapeXMLText(tag),           // Tag 默认值
		escapedPipeline,              // Groovy 脚本
	)

	return config
}

// escapeXMLText 转义文本节点里的 XML 元字符（不是 CDATA 转义）。
// 分支名、仓库 URL、模板名都可能含 & 或尖括号，不转义会渲染出非法 XML，Jenkins 直接拒收。
func escapeXMLText(content string) string {
	return strings.NewReplacer(
		"&", "&amp;",
		"<", "&lt;",
		">", "&gt;",
		"\"", "&quot;",
		"'", "&apos;",
	).Replace(content)
}

// ✅ XML 转义函数
func escapeXMLContent(content string) string {
	replacer := strings.NewReplacer(
		"]]>", "]]]]><![CDATA[>", // 处理 CDATA 结束符
	)
	return replacer.Replace(content)
}
