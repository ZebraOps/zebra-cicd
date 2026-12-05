package api

import (
	"fmt"
	"io"
	"net/http"
	"strconv"
	"sync"

	"github.com/ZebraOps/zebra-cicd/internal/service"
	"github.com/ZebraOps/zebra-cicd/internal/types"
	"github.com/gin-gonic/gin"
	"github.com/gorilla/websocket"
	"k8s.io/client-go/tools/remotecommand"
)

var termUpgrader = websocket.Upgrader{
	ReadBufferSize:  4096,
	WriteBufferSize: 4096,
	// 同源部署，前端与 API 走同一个 nginx；这里放开 Origin 校验交给上游鉴权
	CheckOrigin: func(r *http.Request) bool { return true },
}

// wsTerminal 把 WebSocket 桥到 SPDY exec 的 TTY 流
type wsTerminal struct {
	conn   *websocket.Conn
	resize chan remotecommand.TerminalSize
	once   sync.Once
}

func (t *wsTerminal) Write(p []byte) (int, error) {
	if err := t.conn.WriteMessage(websocket.BinaryMessage, p); err != nil {
		return 0, err
	}
	return len(p), nil
}

// Read 从 WebSocket 读键盘输入。
//
// 约定：控制帧以 <NUL> 开头（<NUL>resize:COLS:ROWS），其余一律当作按键原始字节。
// 一开始用 JSON 包一层，实测发现提示符里会把整段 JSON 原样敲进 shell ——
// 说明那条解析路径不可靠，改成最朴素的「能直传就直传」。
func (t *wsTerminal) Read(p []byte) (int, error) {
	for {
		_, data, err := t.conn.ReadMessage()
		if err != nil {
			return 0, err
		}
		if len(data) > 8 && data[0] == 0 && string(data[1:7]) == "resize" {
			var cols, rows uint16
			fmt.Sscanf(string(data[8:]), "%d:%d", &cols, &rows)
			select {
			case t.resize <- remotecommand.TerminalSize{Width: cols, Height: rows}:
			default:
			}
			continue
		}
		return copy(p, data), nil
	}
}

func (t *wsTerminal) Next() *remotecommand.TerminalSize {
	size, ok := <-t.resize
	if !ok {
		return nil
	}
	return &size
}

// TerminalHandler 交互式终端
func TerminalHandler(c *gin.Context, svc *service.K8SService) {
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

	audit(c, service.ActionPodTerminal, "pod", c.Param("pod"),
		"打开容器终端 "+c.Query("namespace")+"/"+c.Param("pod")+" 容器="+c.Query("container"),
		"success", uint(id), 0, c.Query("namespace"))

	term := &wsTerminal{conn: conn, resize: make(chan remotecommand.TerminalSize, 8)}
	done := make(chan struct{})
	go func() {
		defer close(done)
		defer close(term.resize)
		_ = svc.PodTerminal(c.Request.Context(), uint(id), c.Query("namespace"), c.Param("pod"),
			c.Query("container"), c.Query("shell"), service.TerminalIO{
				Stdin: term, Stdout: term, Queue: term,
			})
		// 会话结束：告诉前端一声，然后关连接
		_ = conn.WriteMessage(websocket.TextMessage, []byte("\r\n[会话已结束]\r\n"))
	}()

	// 注意：这里绝不能再 ReadMessage —— 键盘输入由 wsTerminal.Read 独占读取，
	// 两个 reader 抢同一个连接会把输入吞掉（表现为「终端连上了但敲字没反应」）。
	<-done
}

// DownloadHandler 下载容器内文件/目录（tar 流）
func DownloadHandler(c *gin.Context, svc *service.K8SService) {
	id, err := strconv.Atoi(c.Param("id"))
	if err != nil {
		types.Error(c, http.StatusBadRequest, "invalid id format")
		return
	}
	data, name, err := svc.DownloadTar(uint(id), c.Query("namespace"), c.Param("pod"), c.Query("container"), c.Query("path"))
	if err != nil {
		types.Error(c, http.StatusInternalServerError, err.Error())
		return
	}
	c.Header("Content-Disposition", "attachment; filename=\""+name+"\"")
	c.Data(http.StatusOK, "application/x-tar", data)
}

// UploadHandler 上传文件到容器（multipart，服务端打成 tar 解开）
func UploadHandler(c *gin.Context, svc *service.K8SService) {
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
	msg, err := svc.UploadTar(uint(id), c.Query("namespace"), c.Param("pod"), c.Query("container"), c.DefaultQuery("dir", "/tmp"), tarBytes)
	if err != nil {
		types.Error(c, http.StatusInternalServerError, err.Error())
		return
	}
	types.Success(c, map[string]interface{}{"message": msg, "filename": header.Filename, "size": len(content)})
}
