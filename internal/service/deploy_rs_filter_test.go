package service

import (
	"context"
	"testing"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes/fake"
)

func replicaSet(dep *appsv1.Deployment, hash string, template corev1.PodTemplateSpec) *appsv1.ReplicaSet {
	one := int32(1)
	zero := int32(0)
	replicas := &one
	if hash == "old" {
		replicas = &zero
	}
	return &appsv1.ReplicaSet{
		ObjectMeta: metav1.ObjectMeta{
			Name:      dep.Name + "-" + hash,
			Namespace: dep.Namespace,
			Labels:    map[string]string{"pod-template-hash": hash},
			OwnerReferences: []metav1.OwnerReference{{
				APIVersion: "apps/v1", Kind: "Deployment", Name: dep.Name, UID: dep.UID, Controller: boolPtr(true),
			}},
		},
		Spec: appsv1.ReplicaSetSpec{
			Replicas: replicas,
			Selector: dep.Spec.Selector,
			Template: template,
		},
	}
}

func boolPtr(b bool) *bool { return &b }

// 旧 ReplicaSet 的 Pod 卡在 ImagePullBackOff 时，新版本不该被判失败。
// （实测踩过：模板改错过一次，旧 Pod 一直拉不到镜像，之后每次发布都是"镜像拉取失败"，
// 而新版本其实早就跑起来了。）
func TestFatalPodState_IgnoresOldReplicaSetPods(t *testing.T) {
	dep := newDeployment("default", "demo", 1, 3)

	oldTemplate := dep.Spec.Template.DeepCopy()
	oldTemplate.Spec.Containers[0].Image = "registry.invalid/missing:1"

	oldRS := replicaSet(dep, "old", *oldTemplate)
	newRS := replicaSet(dep, "new", dep.Spec.Template)

	stuckPod := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{
			Name: "demo-old-abc", Namespace: "default",
			Labels: map[string]string{"app": "demo", "pod-template-hash": "old"},
		},
		Status: corev1.PodStatus{ContainerStatuses: []corev1.ContainerStatus{{
			Name:  "app",
			State: corev1.ContainerState{Waiting: &corev1.ContainerStateWaiting{Reason: "ImagePullBackOff"}},
		}}},
	}
	goodPod := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{
			Name: "demo-new-xyz", Namespace: "default",
			Labels: map[string]string{"app": "demo", "pod-template-hash": "new"},
		},
		Status: corev1.PodStatus{
			Conditions: []corev1.PodCondition{{Type: corev1.PodReady, Status: corev1.ConditionTrue}},
			ContainerStatuses: []corev1.ContainerStatus{{
				Name:  "app",
				State: corev1.ContainerState{Running: &corev1.ContainerStateRunning{}},
				Ready: true,
			}},
		},
	}

	client := fake.NewSimpleClientset(dep, oldRS, newRS, stuckPod, goodPod)
	svc := &DeployService{}

	reason, pod, found := svc.fatalPodState(context.Background(), client, dep)
	if found {
		t.Fatalf("不该被判失败：命中了旧 RS 的 Pod %s（%s）", pod, reason)
	}
}
