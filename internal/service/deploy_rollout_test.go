package service

import (
	"context"
	"strings"
	"testing"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes/fake"
)

func newDeployment(ns, name string, replicas int32, generation int64) *appsv1.Deployment {
	r := replicas
	return &appsv1.Deployment{
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: ns, Generation: generation},
		Spec: appsv1.DeploymentSpec{
			Replicas: &r,
			Selector: &metav1.LabelSelector{MatchLabels: map[string]string{"app": name}},
			Template: corev1.PodTemplateSpec{
				ObjectMeta: metav1.ObjectMeta{Labels: map[string]string{"app": name}},
				Spec: corev1.PodSpec{
					Containers: []corev1.Container{{Name: "app", Image: "registry/x:1"}},
				},
			},
		},
	}
}

// 就绪：新版本滚动完成、可用数达标 → 立刻返回，不等到超时
func TestWaitForRollout_Ready(t *testing.T) {
	dep := newDeployment("default", "demo", 1, 2)
	dep.Status = appsv1.DeploymentStatus{
		ObservedGeneration:  2,
		UpdatedReplicas:     1,
		AvailableReplicas:   1,
		UnavailableReplicas: 0,
	}
	client := fake.NewSimpleClientset(dep)

	svc := &DeployService{}
	summary, err := svc.waitForRollout(context.Background(), client, "default", "demo", 5*time.Second, nil, nil)
	if err != nil {
		t.Fatalf("err = %v", err)
	}
	if !strings.Contains(summary, "已就绪") {
		t.Fatalf("summary = %q", summary)
	}
}

// Pod 拉不到镜像 → 立刻失败并说明原因，不等 3 分钟超时
func TestWaitForRollout_FailsFastOnImagePullBackOff(t *testing.T) {
	dep := newDeployment("default", "demo", 1, 2)
	dep.Status = appsv1.DeploymentStatus{ObservedGeneration: 2, UpdatedReplicas: 1, AvailableReplicas: 0, UnavailableReplicas: 1}

	pod := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Name: "demo-abc", Namespace: "default", Labels: map[string]string{"app": "demo"}},
		Status: corev1.PodStatus{
			ContainerStatuses: []corev1.ContainerStatus{{
				Name:  "app",
				State: corev1.ContainerState{Waiting: &corev1.ContainerStateWaiting{Reason: "ImagePullBackOff", Message: "pull access denied"}},
			}},
		},
	}
	client := fake.NewSimpleClientset(dep, pod)

	svc := &DeployService{}
	start := time.Now()
	_, err := svc.waitForRollout(context.Background(), client, "default", "demo", 60*time.Second, nil, nil)
	if err == nil {
		t.Fatal("期望报错，实际为 nil")
	}
	if !strings.Contains(err.Error(), "镜像拉不下来") || !strings.Contains(err.Error(), "ImagePullBackOff") {
		t.Fatalf("err = %v, 期望说明镜像拉取失败并带上原因", err)
	}
	if elapsed := time.Since(start); elapsed > 10*time.Second {
		t.Fatalf("耗时 %v，应该在几秒内快速失败", elapsed)
	}
}

// ContainerCreating 属于正常过程，不能当失败
func TestWaitForRollout_ContainerCreatingIsNotFatal(t *testing.T) {
	dep := newDeployment("default", "demo", 1, 2)
	dep.Status = appsv1.DeploymentStatus{ObservedGeneration: 2, UpdatedReplicas: 1, AvailableReplicas: 0, UnavailableReplicas: 1}
	pod := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Name: "demo-abc", Namespace: "default", Labels: map[string]string{"app": "demo"}},
		Status: corev1.PodStatus{
			ContainerStatuses: []corev1.ContainerStatus{{
				Name:  "app",
				State: corev1.ContainerState{Waiting: &corev1.ContainerStateWaiting{Reason: "ContainerCreating"}},
			}},
		},
	}
	client := fake.NewSimpleClientset(dep, pod)

	svc := &DeployService{}
	_, err := svc.waitForRollout(context.Background(), client, "default", "demo", 3*time.Second, nil, nil)
	if err == nil || !strings.Contains(err.Error(), "超时") {
		t.Fatalf("err = %v, 期望是超时（而不是被判成致命失败）", err)
	}
}
