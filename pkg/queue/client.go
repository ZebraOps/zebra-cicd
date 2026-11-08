package queue

import (
	"encoding/json"
	"fmt"
	"time"

	"github.com/hibiken/asynq"
)

const TypeDeployTask = "deploy:process"

type DeployTaskPayload struct {
	TaskID uint `json:"task_id"`
}

type Client struct {
	client *asynq.Client
}

func NewClient(addr, password string, db int) *Client {
	return &Client{
		client: asynq.NewClient(asynq.RedisClientOpt{
			Addr:     addr,
			Password: password,
			DB:       db,
		}),
	}
}

func (c *Client) Close() error {
	return c.client.Close()
}

// EnqueueDeployTask 将部署任务入队。
// asynq.TaskID 保证同一 taskID 不会被重复入队（幂等），重复调用返回 asynq.ErrTaskIDConflict。
func (c *Client) EnqueueDeployTask(taskID uint) error {
	payload, err := json.Marshal(DeployTaskPayload{TaskID: taskID})
	if err != nil {
		return fmt.Errorf("marshal deploy payload: %w", err)
	}
	task := asynq.NewTask(
		TypeDeployTask,
		payload,
		// TaskID 带上纳秒时间戳：同一任务重试（批次「从失败处重试」）要能再次入队，
		// 固定的 deploy:<id> 会被 asynq 判成 ID 冲突（ErrTaskIDConflict）
		asynq.TaskID(fmt.Sprintf("deploy:%d:%d", taskID, time.Now().UnixNano())),
		// 不自动重试：一次失败会重跑整条流水线（Jenkins 再构建一遍），
		// 状态在 BUILDING/DEPLOYING 之间来回翻，互斥锁也跟着疯，
		// 自动回滚还可能被触发多次。要重试由人点「重新发布」。
		asynq.MaxRetry(0),
		asynq.Timeout(35*time.Minute),
		asynq.Queue("deploy"),
	)
	_, err = c.client.Enqueue(task)
	return err
}
