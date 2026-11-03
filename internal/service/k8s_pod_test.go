package service

import (
	"testing"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

func TestParseLabels(t *testing.T) {
	cases := []struct {
		name string
		in   string
		want map[string]string
	}{
		{"空字符串", "", map[string]string{}},
		{"单个标签", "app=calc-api", map[string]string{"app": "calc-api"}},
		{"多个标签", "app=calc-api,env=prod", map[string]string{"app": "calc-api", "env": "prod"}},
		{"值为空", "app=", map[string]string{"app": ""}},
		{"多余逗号", "app=calc-api,", map[string]string{"app": "calc-api"}},
		{"值里带等号时不解析", "a=b=c", map[string]string{}},
		{"没有等号不解析", "justkey", map[string]string{}},
		{"不裁剪空格（当前实现）", " a = b ", map[string]string{" a ": " b "}},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := parseLabels(tc.in)
			if len(got) != len(tc.want) {
				t.Fatalf("parseLabels(%q) = %#v, want %#v", tc.in, got, tc.want)
			}
			for k, want := range tc.want {
				if got[k] != want {
					t.Fatalf("parseLabels(%q)=%#v, want %#v", tc.in, got, tc.want)
				}
			}
		})
	}
}

func TestGetPodDetailedStatus(t *testing.T) {
	cases := []struct {
		name string
		pod  *corev1.Pod
		want string
	}{
		{
			name: "无异常时回退到 phase",
			pod: &corev1.Pod{
				Status: corev1.PodStatus{Phase: corev1.PodRunning},
			},
			want: "Running",
		},
		{
			name: "调度失败返回 condition reason",
			pod: &corev1.Pod{
				Status: corev1.PodStatus{
					Phase: corev1.PodPending,
					Conditions: []corev1.PodCondition{
						{Type: corev1.PodScheduled, Status: corev1.ConditionFalse, Reason: "Unschedulable"},
					},
				},
			},
			want: "Unschedulable",
		},
		{
			name: "Ready=false 且容器 CrashLoopBackOff",
			pod: &corev1.Pod{
				Status: corev1.PodStatus{
					Phase: corev1.PodRunning,
					Conditions: []corev1.PodCondition{
						{Type: corev1.PodReady, Status: corev1.ConditionFalse, Reason: "ContainersNotReady"},
					},
					ContainerStatuses: []corev1.ContainerStatus{
						{State: corev1.ContainerState{Waiting: &corev1.ContainerStateWaiting{Reason: "CrashLoopBackOff"}}},
					},
				},
			},
			want: "CrashLoopBackOff",
		},
		{
			name: "Ready=false 且容器已终止",
			pod: &corev1.Pod{
				Status: corev1.PodStatus{
					Phase: corev1.PodRunning,
					Conditions: []corev1.PodCondition{
						{Type: corev1.PodReady, Status: corev1.ConditionFalse, Reason: "ContainersNotReady"},
					},
					ContainerStatuses: []corev1.ContainerStatus{
						{State: corev1.ContainerState{Terminated: &corev1.ContainerStateTerminated{Reason: "OOMKilled"}}},
					},
				},
			},
			want: "OOMKilled",
		},
		{
			name: "没有 condition 时按容器 waiting reason 判断",
			pod: &corev1.Pod{
				Status: corev1.PodStatus{
					Phase: corev1.PodRunning,
					ContainerStatuses: []corev1.ContainerStatus{
						{State: corev1.ContainerState{Waiting: &corev1.ContainerStateWaiting{Reason: "ContainerCreating"}}},
					},
				},
			},
			// ContainerCreating 不在特殊列表里，直接 continue，最后回退到 phase
			want: "Running",
		},
		{
			name: "容器终止但 reason 为空时返回退出码",
			pod: &corev1.Pod{
				Status: corev1.PodStatus{
					Phase: corev1.PodFailed,
					ContainerStatuses: []corev1.ContainerStatus{
						{State: corev1.ContainerState{Terminated: &corev1.ContainerStateTerminated{ExitCode: 137}}},
					},
				},
			},
			want: "Terminated(code:137)",
		},
		{
			name: "容器终止且有 reason",
			pod: &corev1.Pod{
				Status: corev1.PodStatus{
					Phase: corev1.PodFailed,
					ContainerStatuses: []corev1.ContainerStatus{
						{State: corev1.ContainerState{Terminated: &corev1.ContainerStateTerminated{Reason: "Error", ExitCode: 1}}},
					},
				},
			},
			want: "Error",
		},
		{
			name: "Pending 且无容器状态",
			pod: &corev1.Pod{
				ObjectMeta: metav1.ObjectMeta{Name: "p", Namespace: "default"},
				Status:     corev1.PodStatus{Phase: corev1.PodPending},
			},
			want: "Pending",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := getPodDetailedStatus(tc.pod); got != tc.want {
				t.Fatalf("getPodDetailedStatus = %q, want %q", got, tc.want)
			}
		})
	}
}
