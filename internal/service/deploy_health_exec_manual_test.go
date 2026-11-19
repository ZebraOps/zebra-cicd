package service

import (
	"context"
	"os"
	"testing"

	"k8s.io/client-go/tools/clientcmd"
)

// 手动验证 exec 探针：需要真实集群，默认跳过。
//
//	go test ./internal/service -run TestExecProbeManual -v -timeout 120s
//	(ZEBRA_MANUAL_EXEC=1 才会真跑)
//
// 为什么用测试而不是写个临时脚本：execInPod 是内部函数，测试同包才能直接调，
// 而且这条断言本身就是「这个探针在真集群上能拿到退出码」。
func TestExecProbeManual(t *testing.T) {
	if os.Getenv("ZEBRA_MANUAL_EXEC") != "1" {
		t.Skip("设置 ZEBRA_MANUAL_EXEC=1 才跑（需要真实集群）")
	}
	kubeconfig := os.Getenv("KUBECONFIG")
	if kubeconfig == "" {
		home, _ := os.UserHomeDir()
		kubeconfig = home + "/.kube/config"
	}
	cfg, err := clientcmd.BuildConfigFromFlags("", kubeconfig)
	if err != nil {
		t.Fatalf("读 kubeconfig 失败: %v", err)
	}

	ns := os.Getenv("ZEBRA_TEST_NS")
	if ns == "" {
		ns = "go-demo"
	}
	pod := os.Getenv("ZEBRA_TEST_POD")
	if pod == "" {
		t.Skip("需要 ZEBRA_TEST_POD 指定一个 Running 的 Pod")
	}

	ctx := context.Background()

	// 1) 成功命令：退出码 0
	out, code, err := execInPod(ctx, cfg, ns, pod, "", "echo probe-ok")
	if err != nil {
		t.Fatalf("exec 失败: %v", err)
	}
	if code != 0 {
		t.Fatalf("期望退出码 0，实际 %d（输出 %q）", code, out)
	}
	t.Logf("✅ 成功命令：退出码 0，输出 %q", out)

	// 2) 失败命令：退出码非 0，且要能取回来（否则探针永远判「通过」）
	out2, code2, err2 := execInPod(ctx, cfg, ns, pod, "", "exit 7")
	if err2 != nil {
		t.Fatalf("exec 报错（应该是退出码非 0 而不是通道错误）: %v", err2)
	}
	if code2 != 7 {
		t.Fatalf("期望退出码 7，实际 %d", code2)
	}
	t.Logf("✅ 失败命令：退出码 %d，输出 %q", code2, out2)
}
