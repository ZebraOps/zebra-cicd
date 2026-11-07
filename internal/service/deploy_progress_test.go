package service

import (
	"context"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/kubernetes/fake"
	k8stesting "k8s.io/client-go/testing"
)

// 还没就绪时要通过 progress 回调把进度报出去（页面「部署中」不是卡死），
// 第二次查询就绪后返回，回调至少被调过一次。
func TestWaitForRollout_ReportsProgress(t *testing.T) {
	dep := newDeployment("default", "demo", 1, 2)
	dep.Status = appsv1.DeploymentStatus{ObservedGeneration: 2, UpdatedReplicas: 1, AvailableReplicas: 0, UnavailableReplicas: 1}

	client := fake.NewSimpleClientset(dep)

	var gets int32
	client.PrependReactor("get", "deployments", func(action k8stesting.Action) (bool, runtime.Object, error) {
		n := atomic.AddInt32(&gets, 1)
		if n < 2 {
			return false, nil, nil // 第一次走默认（未就绪）
		}
		ready := newDeployment("default", "demo", 1, 2)
		ready.Status = appsv1.DeploymentStatus{ObservedGeneration: 2, UpdatedReplicas: 1, AvailableReplicas: 1, UnavailableReplicas: 0}
		return true, ready, nil
	})

	var progressMsgs []string
	svc := &DeployService{}
	summary, err := svc.waitForRollout(context.Background(), client, "default", "demo", 30*time.Second,
		func(msg string) { progressMsgs = append(progressMsgs, msg) }, nil)
	if err != nil {
		t.Fatalf("err = %v", err)
	}
	if !strings.Contains(summary, "已就绪") {
		t.Fatalf("summary = %q", summary)
	}
	if len(progressMsgs) == 0 {
		t.Fatal("progress 回调一次都没被调用，页面会一直显示「开始部署到K8s集群」")
	}
	if !strings.Contains(progressMsgs[0], "等待就绪") {
		t.Fatalf("progress = %q, 期望包含「等待就绪」", progressMsgs[0])
	}
}

var _ = metav1.GetOptions{}
