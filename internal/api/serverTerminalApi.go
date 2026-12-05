package api

import (
	"io"
	"net/http"
	"strconv"
	"time"

	"github.com/ZebraOps/zebra-cicd/internal/service"
	"github.com/ZebraOps/zebra-cicd/internal/types"
	"github.com/gin-gonic/gin"
	"github.com/gorilla/websocket"
	"k8s.io/client-go/tools/remotecommand"
)

// 节点终端：NodeTerminalHandler 开 SSH shell，ContainerTerminalHandler 进容器
//
// 复用 k8sTerminalApi.go 里的 wsTerminal（NUL 前缀控制帧 + 原始按键直传）。

func NodeTerminalHandler(c *gin.Context, svc *service.ServerService) {
	if !requireCap(c) {
		return
	}
	id, err := strconv.Atoi(c.Param("id"))
	if err != nil {
		types.Error(c, http.StatusBadRequest, "invalid id format")
		return
	}
	conn, err := termUpgrader.Upgrade(c.Writer, c.Request, nil)
	if err != nil {
		return
	}
	defer conn.Close()

	// 审计在升级成功之后写：连不上不算「执行了操作」
	audit(c, service.ActionNodeTerminal, "node", strconv.Itoa(id), "打开 SSH 交互终端", "success", 0, uint(id), "")

	term := &wsTerminal{conn: conn, resize: make(chan remotecommand.TerminalSize, 8)}
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = svc.SSHTerminal(c.Request.Context(), uint(id), "", term, term, term)
		_ = conn.WriteMessage(websocket.TextMessage, []byte("\r\n[会话已结束]\r\n"))
	}()
	<-done
}

func ContainerTerminalHandler(c *gin.Context, svc *service.ServerService) {
	if !requireCap(c) {
		return
	}
	id, err := strconv.Atoi(c.Param("id"))
	if err != nil {
		types.Error(c, http.StatusBadRequest, "invalid id format")
		return
	}
	conn, err := termUpgrader.Upgrade(c.Writer, c.Request, nil)
	if err != nil {
		return
	}
	defer conn.Close()

	audit(c, service.ActionContainerTerminal, "container", c.Param("cid"),
		"进入容器终端", "success", 0, uint(id), "")

	term := &wsTerminal{conn: conn, resize: make(chan remotecommand.TerminalSize, 8)}
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = svc.ContainerTerminal(c.Request.Context(), uint(id), c.Param("cid"), term, term, term)
		_ = conn.WriteMessage(websocket.TextMessage, []byte("\r\n[容器会话已结束]\r\n"))
	}()
	<-done
}

// ContainerLogsHandler 取容器日志
func ContainerLogsHandler(c *gin.Context, svc *service.ServerService) {
	id, err := strconv.Atoi(c.Param("id"))
	if err != nil {
		types.Error(c, http.StatusBadRequest, "invalid id format")
		return
	}
	tail, _ := strconv.Atoi(c.DefaultQuery("tail", "500"))
	since, _ := strconv.ParseInt(c.DefaultQuery("since", "0"), 10, 64)
	// 先记时间再拉：返回给前端的 since 用于下一次增量拉取，避免漏掉这期间的日志
	now := time.Now().Unix()
	text, err := svc.ContainerLogs(uint(id), c.Param("cid"), tail, since)
	if err != nil {
		types.Error(c, http.StatusInternalServerError, err.Error())
		return
	}
	types.Success(c, map[string]interface{}{"content": text, "since": now})
}

// NodeDownloadHandler / NodeUploadHandler：节点文件下载/上传
func NodeDownloadHandler(c *gin.Context, svc *service.ServerService) {
	if !requireCap(c) {
		return
	}
	id, err := strconv.Atoi(c.Param("id"))
	if err != nil {
		types.Error(c, http.StatusBadRequest, "invalid id format")
		return
	}
	data, name, err := svc.DownloadPath(uint(id), c.Query("path"), c.Query("container"))
	result := "success"
	if err != nil {
		result = "failed"
	}
	audit(c, service.ActionNodeDownload, "node", strconv.Itoa(id),
		"下载 "+c.Query("path"), result, 0, uint(id), "")
	if err != nil {
		types.Error(c, http.StatusInternalServerError, err.Error())
		return
	}
	c.Header("Content-Disposition", "attachment; filename=\""+name+"\"")
	c.Data(http.StatusOK, "application/x-tar", data)
}

func NodeUploadHandler(c *gin.Context, svc *service.ServerService) {
	if !requireCap(c) {
		return
	}
	id, err := strconv.Atoi(c.Param("id"))
	if err != nil {
		types.Error(c, http.StatusBadRequest, "invalid id format")
		return
	}
	file, header, err := c.Request.FormFile("file")
	if err != nil {
		types.Error(c, http.StatusBadRequest, "缺少 file 字段")
		return
	}
	defer file.Close()
	content, err := io.ReadAll(io.LimitReader(file, 50<<20))
	if err != nil {
		types.Error(c, http.StatusBadRequest, err.Error())
		return
	}
	tarBytes, err := service.TarSingleFile(header.Filename, content)
	if err != nil {
		types.Error(c, http.StatusInternalServerError, err.Error())
		return
	}
	msg, err := svc.UploadPath(uint(id), c.DefaultQuery("dir", "/tmp"), c.Query("container"), tarBytes)
	if err != nil {
		types.Error(c, http.StatusInternalServerError, err.Error())
		return
	}
	types.Success(c, map[string]interface{}{"message": msg, "filename": header.Filename, "size": len(content)})
}
