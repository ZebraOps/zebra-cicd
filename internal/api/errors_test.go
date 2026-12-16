package api

import (
	"errors"
	"fmt"
	"net/http"
	"testing"

	"gorm.io/gorm"
)

func TestClassifyWriteError(t *testing.T) {
	cases := []struct {
		name string
		err  error
		want int
	}{
		{"重复键 → 409", fmt.Errorf("ERROR: duplicate key value violates unique constraint \"idx_image_repositories_name\" (SQLSTATE 23505)"), http.StatusConflict},
		{"记录不存在 → 404", errors.New("服务器不存在: record not found"), http.StatusNotFound},
		{"gorm 未找到 → 404", gorm.ErrRecordNotFound, http.StatusNotFound},
		{"外键违约 → 400", errors.New("insert violates foreign key constraint"), http.StatusBadRequest},
		{"容器不存在 → 404", errors.New("Error response from daemon: No such container: abc"), http.StatusNotFound},
		{"非法动作 → 400", errors.New("不支持的动作: xyz（仅支持 start / stop / restart）"), http.StatusBadRequest},
		{"真实故障 → 500", errors.New("dial tcp 10.0.0.1:22: connect: connection refused"), http.StatusInternalServerError},
	}
	for _, c := range cases {
		if got, _ := classifyWriteError(c.err); got != c.want {
			t.Errorf("%s: got %d want %d", c.name, got, c.want)
		}
	}
}
