package service

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"time"

	"github.com/ZebraOps/zebra-cicd/internal/model"
	"github.com/ZebraOps/zebra-cicd/pkg/log"
	"gorm.io/gorm"
)

// 批量发布：一次把多个应用发到同一个环境。
//
// 为什么是「串行」而不是「并行」：
//   - 并行会把集群同时推向多个滚动更新，节点资源吃紧时互相拖垮，最后一起超时；
//   - 出问题时人也判断不出是哪一步炸的。
//
// 顺序就是用户提交时给的顺序，不做拓扑推断——服务依赖关系只有人知道。

const (
	BatchOnFailureStop     = "stop"
	BatchOnFailureContinue = "continue"
)

// BatchRequest 建批次请求
type BatchRequest struct {
	EnvID          uint   `json:"env_id"`
	ApplicationIDs []uint `json:"application_ids"`
	OnFailure      string `json:"on_failure"` // stop | continue，默认 stop
	GitRef         string `json:"git_ref"`
	Operator       string `json:"-"`
}

func newBatchID() string {
	b := make([]byte, 8)
	if _, err := rand.Read(b); err != nil {
		return fmt.Sprintf("b%d", time.Now().UnixNano())
	}
	return "b" + hex.EncodeToString(b)
}

// CreateBatch 建批次：所有任务一次性落库，只有第一条入队，后面的等前一条到终态再放行。
func (s *DeployService) CreateBatch(req BatchRequest) (batchID string, taskIDs []uint, err error) {
	if req.EnvID == 0 || len(req.ApplicationIDs) == 0 {
		return "", nil, fmt.Errorf("环境与至少一个应用必填")
	}
	if req.OnFailure == "" {
		req.OnFailure = BatchOnFailureStop
	}
	if req.OnFailure != BatchOnFailureStop && req.OnFailure != BatchOnFailureContinue {
		return "", nil, fmt.Errorf("失败策略只能是 stop 或 continue")
	}

	// 先整体校验，一条不合格就整批拒绝：
	// 发到一半才发现第三个应用没配部署配置，是最难收拾的情况。
	type resolved struct {
		appID uint
		pre   *DeployPreflight
	}
	items := make([]resolved, 0, len(req.ApplicationIDs))
	problems := []string{}

	for _, appID := range req.ApplicationIDs {
		pre, e := s.ResolvePreflight(appID, req.EnvID)
		if e != nil {
			problems = append(problems, fmt.Sprintf("应用 %d: %v", appID, e))
			continue
		}
		if !pre.Ready {
			problems = append(problems, fmt.Sprintf("应用 %d: %s", appID, joinBlockers(pre.Blockers)))
			continue
		}
		if active := s.activeTaskFor(appID, req.EnvID); active != nil {
			problems = append(problems, fmt.Sprintf("应用 %d: 已有进行中的任务 #%d（%s）", appID, active.ID, active.Status))
			continue
		}
		items = append(items, resolved{appID: appID, pre: pre})
	}
	if len(problems) > 0 {
		return "", nil, fmt.Errorf("批次无法创建：%s", joinChinese(problems))
	}

	batchID = newBatchID()
	gitRef := req.GitRef
	if gitRef == "" {
		gitRef = "main"
	}

	for i, it := range items {
		t := &model.DeployTask{
			ProjectID:      it.appID,
			EnvID:          req.EnvID,
			GitRef:         gitRef,
			K8sClusterID:   it.pre.K8sClusterID,
			K8sNamespace:   it.pre.K8sNamespace,
			JenkinsJobName: it.pre.JenkinsJobName,
			HarborProject:  it.pre.HarborProject,
			ImageName:      it.pre.ImageName,
			DeploymentName: it.pre.DeploymentName,
			Operator:       req.Operator,
			BatchID:        batchID,
			BatchSeq:       i + 1,
			BatchOnFailure: req.OnFailure,
		}
		if err := s.createTaskRecord(t); err != nil {
			// 中途失败：把已建的任务全部取消，不留半个批次在库里
			s.cancelBatchTasks(batchID, fmt.Sprintf("批次创建中断：%v", err))
			return "", nil, fmt.Errorf("创建第 %d 条任务失败: %v", i+1, err)
		}
		taskIDs = append(taskIDs, t.ID)
	}

	if len(taskIDs) > 0 {
		if err := s.enqueueOrFail(taskIDs[0]); err != nil {
			s.cancelBatchTasks(batchID, fmt.Sprintf("首条任务入队失败：%v", err))
			return "", nil, err
		}
	}
	return batchID, taskIDs, nil
}

// advanceBatchTask 在一条任务到终态后被调用：放行下一条，或者停掉后面所有任务。
func (s *DeployService) advanceBatchTask(taskID uint) {
	var t model.DeployTask
	if err := s.db.First(&t, taskID).Error; err != nil || t.BatchID == "" {
		return
	}

	var next model.DeployTask
	err := s.db.Where("batch_id = ? AND batch_seq > ?", t.BatchID, t.BatchSeq).
		Order("batch_seq ASC").First(&next).Error
	if err != nil {
		if err != gorm.ErrRecordNotFound {
			log.S().Warnf("批次 %s: 查询下一条任务失败: %v", t.BatchID, err)
		}
		return // 批次跑完了
	}
	if next.Status != TaskStatusPending {
		return // 已经被取消或已跑过
	}

	switch {
	case t.Status == TaskStatusSuccess:
		log.S().Infof("批次 %s: 任务 #%d 成功，放行 #%d", t.BatchID, t.ID, next.ID)
		if err := s.enqueueOrFail(next.ID); err != nil {
			log.S().Errorf("批次 %s: 放行任务 #%d 失败: %v", t.BatchID, next.ID, err)
			s.cancelBatchTasksFrom(t.BatchID, next.BatchSeq, fmt.Sprintf("任务 #%d 入队失败，批次停止", next.ID))
		}
	case t.Status == TaskStatusFailed && t.BatchOnFailure == BatchOnFailureContinue:
		log.S().Infof("批次 %s: 任务 #%d 失败，策略=continue，继续放行 #%d", t.BatchID, t.ID, next.ID)
		if err := s.enqueueOrFail(next.ID); err != nil {
			s.cancelBatchTasksFrom(t.BatchID, next.BatchSeq, fmt.Sprintf("任务 #%d 入队失败，批次停止", next.ID))
		}
	default:
		// 失败且策略=stop，或被取消：后面的全部作废
		msg := fmt.Sprintf("批次停止：前序任务 #%d %s，后续任务未执行", t.ID, statusText(t.Status))
		s.cancelBatchTasksFrom(t.BatchID, next.BatchSeq, msg)
	}
}

func statusText(st string) string {
	switch st {
	case TaskStatusFailed:
		return "失败"
	case TaskStatusCancelled:
		return "被取消"
	case TaskStatusSuccess:
		return "成功"
	}
	return st
}

// cancelBatchTasksFrom 把批次里 seq >= from 且仍未开始的任务标为 CANCELLED
func (s *DeployService) cancelBatchTasksFrom(batchID string, from int, message string) {
	var pending []model.DeployTask
	if err := s.db.Where("batch_id = ? AND batch_seq >= ? AND status = ?", batchID, from, TaskStatusPending).
		Find(&pending).Error; err != nil {
		log.S().Warnf("批次 %s: 查询待取消任务失败: %v", batchID, err)
		return
	}
	for _, t := range pending {
		// PENDING -> CANCELLED 是合法迁移；取消原因要写清"为什么没发"
		s.applyTaskStatus(t.ID, TaskStatusPending, TaskStatusCancelled, message)
	}
}

// cancelBatchTasks 取消批次里所有未完成任务（创建中断、用户主动取消）
func (s *DeployService) cancelBatchTasks(batchID, message string) {
	s.cancelBatchTasksFrom(batchID, 1, message)
}

// CancelBatch 用户主动取消整个批次：进行中的那条也会被取消（worker 会在阶段边界退出）
func (s *DeployService) CancelBatch(batchID, operator string) (cancelled int, err error) {
	var tasks []model.DeployTask
	if err := s.db.Where("batch_id = ?", batchID).Order("batch_seq").Find(&tasks).Error; err != nil {
		return 0, err
	}
	if len(tasks) == 0 {
		return 0, fmt.Errorf("批次不存在")
	}
	msg := fmt.Sprintf("%s 取消了整个批次", operator)
	for _, t := range tasks {
		switch t.Status {
		case TaskStatusPending:
			if s.applyTaskStatus(t.ID, TaskStatusPending, TaskStatusCancelled, msg) {
				cancelled++
			}
		case TaskStatusBuilding, TaskStatusPushing, TaskStatusDeploying:
			if e := s.CancelTask(t.ID, operator); e == nil {
				cancelled++
			}
		}
	}
	return cancelled, nil
}

// ListBatch 按序号返回批次里的全部任务
func (s *DeployService) ListBatch(batchID string) ([]model.DeployTask, error) {
	var tasks []model.DeployTask
	err := s.db.Where("batch_id = ?", batchID).Order("batch_seq ASC").Find(&tasks).Error
	return tasks, err
}

// ResumeBatches 进程重启后的补救：批次里若「没有进行中的任务、但还有 PENDING」，
// 说明上一条跑完时进程挂了，没来得及放行下一条。把最早的那条放行。
func (s *DeployService) ResumeBatches() {
	var pending []model.DeployTask
	if err := s.db.Where("batch_id <> '' AND status = ?", TaskStatusPending).
		Order("batch_id, batch_seq").Find(&pending).Error; err != nil {
		log.S().Warnf("扫描未完成批次失败: %v", err)
		return
	}

	seen := map[string]bool{}
	for _, t := range pending {
		if seen[t.BatchID] {
			continue
		}
		seen[t.BatchID] = true

		var active int64
		s.db.Model(&model.DeployTask{}).
			Where("batch_id = ? AND status IN ?", t.BatchID, activeTaskStatuses).
			Count(&active)
		if active > 0 {
			continue // 批次正在跑，别插手
		}

		// 找到的 pending 是按 seq 升序的第一条
		log.S().Infof("批次 %s: 恢复执行，放行任务 #%d", t.BatchID, t.ID)
		if err := s.enqueueOrFail(t.ID); err != nil {
			log.S().Errorf("批次 %s: 恢复失败: %v", t.BatchID, err)
		}
	}
}

func joinBlockers(b []string) string { return joinChinese(b) }

func joinChinese(items []string) string {
	out := ""
	for i, s := range items {
		if i > 0 {
			out += "；"
		}
		out += s
	}
	return out
}
