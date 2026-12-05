package service

import (
	"strings"
	"testing"

	"github.com/ZebraOps/zebra-cicd/internal/model"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

// deploymentObject 构造一个最小可用的 Deployment unstructured 对象。
func deploymentObject(spec map[string]interface{}) *unstructured.Unstructured {
	return &unstructured.Unstructured{Object: map[string]interface{}{
		"apiVersion": "apps/v1",
		"kind":       "Deployment",
		"metadata": map[string]interface{}{
			"name":      "calc-api",
			"namespace": "zebra-test",
		},
		"spec": spec,
	}}
}

// TestApplyDeployment_SelectorGuard 覆盖 C4：模板缺 spec.selector 时必须返回明确错误。
// clientset 传 nil —— 只要代码走到任何 k8s 调用就会 panic，因此这条用例同时证明
// 校验发生在提交 apply 之前，不会再把模板错误变成 nil pointer panic。
func TestApplyDeployment_SelectorGuard(t *testing.T) {
	svc := &DeployService{}
	task := &model.DeployTask{ImageTag: "20241104123045"}

	t.Run("缺少 spec.selector 返回校验错误", func(t *testing.T) {
		obj := deploymentObject(map[string]interface{}{
			"replicas": 1,
			"template": map[string]interface{}{
				"spec": map[string]interface{}{
					"containers": []interface{}{
						map[string]interface{}{
							"name":  "calc-api",
							"image": "registry:5000/zebra/calc-api:1.0",
						},
					},
				},
			},
		})

		_, err := svc.prepareDeploymentObject(obj, task)
		if err == nil {
			t.Fatal("期望缺少 spec.selector 的校验错误，实际为 nil")
		}
		if !strings.Contains(err.Error(), "spec.selector") {
			t.Fatalf("错误 = %q, 应包含 spec.selector", err.Error())
		}
		if !strings.Contains(err.Error(), "zebra-test/calc-api") {
			t.Fatalf("错误 = %q, 应包含资源定位信息 zebra-test/calc-api", err.Error())
		}
	})

	t.Run("spec 整体缺失同样被拦截", func(t *testing.T) {
		obj := deploymentObject(map[string]interface{}{})

		_, err := svc.prepareDeploymentObject(obj, task)
		if err == nil || !strings.Contains(err.Error(), "spec.selector") {
			t.Fatalf("错误 = %v, want 包含 spec.selector", err)
		}
	})
}
