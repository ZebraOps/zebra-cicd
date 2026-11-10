package api

import (
	"net/http"
	"strconv"

	"github.com/ZebraOps/ZebraCICD/internal/service"
	"github.com/ZebraOps/ZebraCICD/internal/types"
	"github.com/gin-gonic/gin"
	"github.com/gorilla/websocket"
	"k8s.io/client-go/tools/remotecommand"
)

// 节点终端：NodeTerminalHandler 开 SSH shell，ContainerTerminalHandler 进容器
//
// 复用 k8sTerminalApi.go 里的 wsTerminal（NUL 前缀控制帧 + 原始按键直传）。

func NodeTerminalHandler(c *gin.Context, svc *service.ServerService) {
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
	text, err := svc.ContainerLogs(uint(id), c.Param("cid"), tail)
	if err != nil {
		types.Error(c, http.StatusInternalServerError, err.Error())
		return
	}
	types.Success(c, map[string]interface{}{"content": text})
}
