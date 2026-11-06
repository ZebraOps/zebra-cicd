package model

import "time"

// DeployTaskEvent 记录一次部署任务的状态迁移，用来在页面上画时间线。
//
// 为什么单独建表而不是只留 DeployTask.Message：
//   - 只看最新一条说明，排障时不知道「卡在哪一步、每步花了多久」；
//   - 构建 3 分钟、推送 20 秒这类信息只有按时间排开才看得出来；
//   - 一次发布会迁移 4~6 次（BUILDING → PUSHING → DEPLOYING → SUCCESS/FAILED），
//     每次的 message 都不一样，覆盖掉就丢了。
type DeployTaskEvent struct {
	ID        uint      `gorm:"primaryKey" json:"id"`
	TaskID    uint      `gorm:"index;comment:部署任务ID" json:"task_id"`
	From      string    `gorm:"size:50;comment:迁移前状态" json:"from"`
	To        string    `gorm:"size:50;comment:迁移后状态" json:"to"`
	Message   string    `gorm:"type:text;comment:这一步的说明/失败原因" json:"message"`
	CreatedAt time.Time `json:"created_at"`
}
