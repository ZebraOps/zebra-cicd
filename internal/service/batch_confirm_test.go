package service

import "testing"

// 预览后必须「同批机器 + 同一条命令」才能执行，且确认码只能用一次
func TestBatchConfirmHappyPath(t *testing.T) {
	ids := []uint{1, 2, 3}
	token := issueBatchConfirm(ids, "df -h")
	if err := ConsumeBatchConfirm(token, ids, "df -h"); err != nil {
		t.Fatalf("同 ids 同命令应通过，得到 %v", err)
	}
	if err := ConsumeBatchConfirm(token, ids, "df -h"); err == nil {
		t.Fatal("确认码不能被重复使用")
	}
}

func TestBatchConfirmRejectsChangedCommand(t *testing.T) {
	ids := []uint{1}
	token := issueBatchConfirm(ids, "df -h")
	if err := ConsumeBatchConfirm(token, ids, "rm -rf /data"); err == nil {
		t.Fatal("预览的是 df -h，改成 rm 必须拒绝")
	}
}

func TestBatchConfirmRejectsChangedTargets(t *testing.T) {
	token := issueBatchConfirm([]uint{1}, "df -h")
	if err := ConsumeBatchConfirm(token, []uint{1, 2}, "df -h"); err == nil {
		t.Fatal("预览 1 台、执行 2 台必须拒绝")
	}
}

func TestBatchConfirmRejectsUnknownToken(t *testing.T) {
	if err := ConsumeBatchConfirm("not-a-token", []uint{1}, "df -h"); err == nil {
		t.Fatal("无效确认码必须拒绝")
	}
}
