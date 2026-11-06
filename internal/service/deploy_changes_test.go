package service

import (
	"testing"

	"gopkg.in/yaml.v2"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

// 回归：yaml.v2 把 containerPort 解析成 int，k8s 的 DeepCopyJSONValue 只认 int64/float64，
// 带 int 去 unstructured 深拷贝会 panic（worker 反复重启同一条任务就是这个原因）。
func TestApplyYamlTypes_NoPanicOnIntPorts(t *testing.T) {
	const doc = `
apiVersion: apps/v1
kind: Deployment
metadata:
  name: demo
  namespace: default
spec:
  replicas: 1
  template:
    spec:
      containers:
        - name: app
          image: 172.19.0.1:5000/zebraops/todo-service:20261106220553
          ports:
            - containerPort: 8000
`

	var raw map[string]interface{}
	if err := yaml.Unmarshal([]byte(doc), &raw); err != nil {
		t.Fatalf("yaml: %v", err)
	}

	svc := &DeployService{}
	converted := svc.convertMapToStringKey(raw).(map[string]interface{})
	converted = toJSONCompatibleMap(converted)

	obj := &unstructured.Unstructured{Object: converted}

	if got := deploymentImageFrom(obj); got != "172.19.0.1:5000/zebraops/todo-service:20261106220553" {
		t.Fatalf("image = %q", got)
	}

	// 原来这里会 panic: cannot deep copy int
	if _, err := obj.DeepCopy().MarshalJSON(); err != nil {
		t.Fatalf("deepcopy/marshal: %v", err)
	}
}
