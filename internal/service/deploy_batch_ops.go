package service

import (
	"fmt"
	"sort"
	"time"

	"github.com/ZebraOps/zebra-cicd/internal/model"
	"github.com/ZebraOps/zebra-cicd/pkg/log"
)

// 批次的两个补救动作：从失败处重试、调整未执行任务的顺序。
//
// 为什么要重试：批次里第三条失败，前面两条已经上线，重发整批会把它们再滚一遍。
// 只把"没成功的"重新跑，才是运维真正要的。

// RetryBatchFrom 从指定序号开始，把失败/取消的任务重置为待执行，然后放行第一条。
// fromSeq<=0 表示"从第一个没成功的开始"。
func (s *DeployService) RetryBatchFrom(batchID string, fromSeq int) (retried int, firstTaskID uint, err error) {
	var tasks []model.DeployTask
	if err := s.db.Where("batch_id = ?", batchID).Order("batch_seq ASC").Find(&tasks).Error; err != nil {
		return 0, 0, err
	}
	if len(tasks) == 0 {
		return 0, 0, fmt.Errorf("批次不存在")
	}
	for _, t := range tasks {
		if isActiveStatus(t.Status) {
			return 0, 0, fmt.Errorf("批次里还有进行中的任务 #%d，等它结束再重试", t.ID)
		}
	}

	if fromSeq <= 0 {
		for _, t := range tasks {
			if t.Status == TaskStatusFailed || t.Status == TaskStatusCancelled {
				fromSeq = t.BatchSeq
				break
			}
		}
	}
	if fromSeq <= 0 {
		return 0, 0, fmt.Errorf("这个批次没有需要重试的任务")
	}

	now := time.Now()
	for _, t := range tasks {
		if t.BatchSeq < fromSeq {
			continue
		}
		if t.Status != TaskStatusFailed && t.Status != TaskStatusCancelled {
			continue // 已成功的保持不动
		}
		// FAILED/CANCELLED -> PENDING 不是状态机允许的迁移，这里直接改库并在时间线留痕；
		// 语义是"重新排队"，不是"回退状态"。
		if err := s.db.Model(&model.DeployTask{}).Where("id = ?", t.ID).Updates(map[string]interface{}{
			"status": TaskStatusPending, "message": "已重新排队等待执行",
			"started_at": nil, "finished_at": nil, "updated_at": now,
		}).Error; err != nil {
			return retried, 0, err
		}
		_ = s.db.Exec(
			`INSERT INTO deploy_task_events (task_id, "from", "to", message, created_at) VALUES (?, ?, ?, ?, ?)`,
			t.ID, t.Status, TaskStatusPending, "手动重试：重新排队", now,
		).Error
		if firstTaskID == 0 {
			firstTaskID = t.ID
		}
		retried++
	}
	if firstTaskID == 0 {
		return 0, 0, fmt.Errorf("没有需要重试的任务")
	}
	if err := s.enqueueOrFail(firstTaskID); err != nil {
		return retried, firstTaskID, err
	}
	log.S().Infof("批次 %s: 从 #%d 重试，共 %d 条", batchID, fromSeq, retried)
	return retried, firstTaskID, nil
}

// ReorderBatch 调整批次顺序。只允许重排"还没成功过"的任务：
// 已成功的任务一旦挪到后面，重试语义就乱了。
func (s *DeployService) ReorderBatch(batchID string, orderedTaskIDs []uint) error {
	var tasks []model.DeployTask
	if err := s.db.Where("batch_id = ?", batchID).Order("batch_seq ASC").Find(&tasks).Error; err != nil {
		return err
	}
	if len(tasks) == 0 {
		return fmt.Errorf("批次不存在")
	}
	for _, t := range tasks {
		if isActiveStatus(t.Status) {
			return fmt.Errorf("批次正在执行中（#%d %s），不能调整顺序", t.ID, t.Status)
		}
	}

	byID := make(map[uint]model.DeployTask, len(tasks))
	for _, t := range tasks {
		byID[t.ID] = t
	}
	seen := map[uint]bool{}
	order := make([]uint, 0, len(tasks))
	for _, id := range orderedTaskIDs {
		t, ok := byID[id]
		if !ok {
			return fmt.Errorf("任务 #%d 不属于这个批次", id)
		}
		if t.Status == TaskStatusSuccess {
			return fmt.Errorf("任务 #%d 已成功，不能调整它的顺序", id)
		}
		if seen[id] {
			return fmt.Errorf("任务 #%d 重复", id)
		}
		seen[id] = true
		order = append(order, id)
	}
	// 没在入参里出现的（已成功的）按原顺序追加到前面，保持相对位置
	successIDs := make([]uint, 0)
	for _, t := range tasks {
		if t.Status == TaskStatusSuccess && !seen[t.ID] {
			successIDs = append(successIDs, t.ID)
		}
	}
	sort.Slice(successIDs, func(i, j int) bool { return byID[successIDs[i]].BatchSeq < byID[successIDs[j]].BatchSeq })
	final := append(successIDs, order...)

	for i, id := range final {
		if err := s.db.Model(&model.DeployTask{}).Where("id = ?", id).
			Update("batch_seq", i+1).Error; err != nil {
			return err
		}
	}
	log.S().Infof("批次 %s: 顺序已调整为 %v", batchID, final)
	return nil
}
