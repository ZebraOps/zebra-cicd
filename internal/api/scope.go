package api

import (
	"net/http"
	"strconv"
	"strings"

	"github.com/ZebraOps/zebra-cicd/internal/service"
	"github.com/ZebraOps/zebra-cicd/internal/types"
	"github.com/gin-gonic/gin"
)

// repoScope 读取网关下发的项目范围（X-Allowed-Repos）。
//
// 约定：
//   - 没这个 header：内部直连 / 老客户端，按「不限」处理
//   - "*"：管理员，不限
//   - ""：受限且一个项目都没有（默认拒绝，不是"没配就全放开"）
//   - "1,2,3"：只允许这三个项目
func repoScope(c *gin.Context) (restrict bool, repoIDs []uint) {
	raw, ok := c.Request.Header["X-Allowed-Repos"]
	if !ok || len(raw) == 0 {
		return false, nil
	}
	v := strings.TrimSpace(raw[0])
	if v == "*" {
		return false, nil
	}
	if v == "" {
		return true, nil
	}
	for _, p := range strings.Split(v, ",") {
		if n, err := strconv.ParseUint(strings.TrimSpace(p), 10, 64); err == nil {
			repoIDs = append(repoIDs, uint(n))
		}
	}
	return true, repoIDs
}

// denyOutOfScope 统一 403 文案：让用户分清"没权限"和"系统坏了"。
func denyOutOfScope(c *gin.Context) {
	types.Error(c, http.StatusForbidden, "无权访问该项目的资源（当前账号未被分配该项目）")
}

// ensureAppInScope 校验某个应用所属项目是否在授权范围内。
// 返回 false 表示已经写过响应，调用方直接 return。
func ensureAppInScope(c *gin.Context, svc *service.DeployService, appID uint) bool {
	restrict, repoIDs := repoScope(c)
	if !restrict {
		return true
	}
	repoID, err := svc.AppRepoID(appID)
	if err != nil {
		types.Error(c, http.StatusNotFound, "应用不存在")
		return false
	}
	for _, id := range repoIDs {
		if id == repoID {
			return true
		}
	}
	denyOutOfScope(c)
	return false
}

// ensureTaskInScope 按任务所属应用校验项目范围。
func ensureTaskInScope(c *gin.Context, svc *service.DeployService, taskID uint) bool {
	restrict, _ := repoScope(c)
	if !restrict {
		return true
	}
	task, err := svc.GetTaskByID(taskID)
	if err != nil {
		types.Error(c, http.StatusNotFound, "任务不存在")
		return false
	}
	return ensureAppInScope(c, svc, task.ProjectID)
}

// ensureBatchInScope 批次里只要有一条任务不属于授权项目就整体拒绝。
// 批次的语义是「一起发」，部分可见等于用户能间接操作别人的项目。
func ensureBatchInScope(c *gin.Context, svc *service.DeployService, batchID string) bool {
	restrict, repoIDs := repoScope(c)
	if !restrict {
		return true
	}
	tasks, err := svc.ListBatch(batchID)
	if err != nil {
		types.Error(c, http.StatusInternalServerError, err.Error())
		return false
	}
	if len(tasks) == 0 {
		types.Error(c, http.StatusNotFound, "批次不存在")
		return false
	}
	appIDs, err := svc.AppIDsByRepos(repoIDs)
	if err != nil {
		types.Error(c, http.StatusInternalServerError, err.Error())
		return false
	}
	for _, t := range tasks {
		ok := false
		for _, id := range appIDs {
			if id == t.ProjectID {
				ok = true
				break
			}
		}
		if !ok {
			denyOutOfScope(c)
			return false
		}
	}
	return true
}