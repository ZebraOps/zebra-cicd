package service

import (
	"strings"
	"testing"
)

const validDeploymentYAML = `apiVersion: apps/v1
kind: Deployment
metadata:
  name: calc-api
  namespace: default
spec:
  replicas: 1
  selector:
    matchLabels:
      app: calc-api
  template:
    metadata:
      labels:
        app: calc-api
    spec:
      containers:
        - name: calc-api
          image: harbor.example.com/zebra/calc-api:{{IMAGE_TAG}}
          ports:
            - containerPort: 8080
`

// TestValidateDeploymentTemplateContent 覆盖 C10：
// 模板入库前必须能解析、至少有一个 Deployment、selector 与 Pod 模板 labels 匹配。
func TestValidateDeploymentTemplateContent(t *testing.T) {
	multiDoc := `apiVersion: v1
kind: Namespace
metadata:
  name: {{NAMESPACE}}
---
apiVersion: v1
kind: ConfigMap
metadata:
  name: calc-api-config
  namespace: {{NAMESPACE}}
data:
  LOG_LEVEL: info
---
apiVersion: v1
kind: Service
metadata:
  name: calc-api
  namespace: {{NAMESPACE}}
spec:
  selector:
    app: calc-api
  ports:
    - port: 80
      targetPort: 8080
---
` + validDeploymentYAML

	cases := []struct {
		name        string
		content     string
		wantErr     bool
		wantMessage string
	}{
		{
			name:    "合法单文档 Deployment",
			content: validDeploymentYAML,
		},
		{
			name:    "合法多文档（Namespace/ConfigMap/Service/Deployment）",
			content: multiDoc,
		},
		{
			// 旧数据里 content 存的是字面量 \n，部署前才展开；校验必须同样处理。
			name:    "字面量换行的历史格式",
			content: strings.ReplaceAll(validDeploymentYAML, "\n", `\n`),
		},
		{
			name: "matchExpressions 能被 Pod 标签满足",
			content: `apiVersion: apps/v1
kind: Deployment
metadata:
  name: calc-api
spec:
  selector:
    matchLabels:
      app: calc-api
    matchExpressions:
      - key: tier
        operator: In
        values: [backend, worker]
      - key: track
        operator: Exists
  template:
    metadata:
      labels:
        app: calc-api
        tier: backend
        track: stable
    spec:
      containers:
        - name: calc-api
          image: calc-api:v1
`,
		},
		{
			name:        "空内容",
			content:     "  \n\t ",
			wantErr:     true,
			wantMessage: "不能为空",
		},
		{
			name:        "非法 YAML",
			content:     "kind: Deployment\nspec: [oops",
			wantErr:     true,
			wantMessage: "解析失败",
		},
		{
			name: "字段类型不匹配（replicas 不是数字）",
			content: `apiVersion: apps/v1
kind: Deployment
metadata:
  name: calc-api
spec:
  replicas: "abc"
  selector:
    matchLabels:
      app: calc-api
`,
			wantErr:     true,
			wantMessage: "Deployment 解析失败",
		},
		{
			name:        "没有 Deployment 资源",
			content:     "apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: cfg\n",
			wantErr:     true,
			wantMessage: "未找到 kind: Deployment",
		},
		{
			name: "缺少 spec.selector",
			content: `apiVersion: apps/v1
kind: Deployment
metadata:
  name: calc-api
spec:
  template:
    metadata:
      labels:
        app: calc-api
    spec:
      containers:
        - name: calc-api
          image: calc-api:v1
`,
			wantErr:     true,
			wantMessage: "缺少 spec.selector",
		},
		{
			name: "spec.selector 为空对象",
			content: `apiVersion: apps/v1
kind: Deployment
metadata:
  name: calc-api
spec:
  selector: {}
  template:
    metadata:
      labels:
        app: calc-api
    spec:
      containers:
        - name: calc-api
          image: calc-api:v1
`,
			wantErr:     true,
			wantMessage: "spec.selector 为空",
		},
		{
			name: "缺少 spec.template.metadata.labels",
			content: `apiVersion: apps/v1
kind: Deployment
metadata:
  name: calc-api
spec:
  selector:
    matchLabels:
      app: calc-api
  template:
    spec:
      containers:
        - name: calc-api
          image: calc-api:v1
`,
			wantErr:     true,
			wantMessage: "缺少 spec.template.metadata.labels",
		},
		{
			name: "selector 的 label 在 Pod 模板里不存在",
			content: `apiVersion: apps/v1
kind: Deployment
metadata:
  name: calc-api
spec:
  selector:
    matchLabels:
      app: calc-api
  template:
    metadata:
      labels:
        app: other-api
    spec:
      containers:
        - name: calc-api
          image: calc-api:v1
`,
			wantErr:     true,
			wantMessage: "不匹配",
		},
		{
			name: "matchExpressions In 未被 Pod 标签满足",
			content: `apiVersion: apps/v1
kind: Deployment
metadata:
  name: calc-api
spec:
  selector:
    matchExpressions:
      - key: tier
        operator: In
        values: [backend]
  template:
    metadata:
      labels:
        app: calc-api
    spec:
      containers:
        - name: calc-api
          image: calc-api:v1
`,
			wantErr:     true,
			wantMessage: "未被 spec.template.metadata.labels 满足",
		},
		{
			name: "matchExpressions DoesNotExist 与标签冲突",
			content: `apiVersion: apps/v1
kind: Deployment
metadata:
  name: calc-api
spec:
  selector:
    matchLabels:
      app: calc-api
    matchExpressions:
      - key: app
        operator: DoesNotExist
  template:
    metadata:
      labels:
        app: calc-api
    spec:
      containers:
        - name: calc-api
          image: calc-api:v1
`,
			wantErr:     true,
			wantMessage: "DoesNotExist",
		},
		{
			name: "不支持的 operator",
			content: `apiVersion: apps/v1
kind: Deployment
metadata:
  name: calc-api
spec:
  selector:
    matchLabels:
      app: calc-api
    matchExpressions:
      - key: replicas
        operator: Gt
        values: ["3"]
  template:
    metadata:
      labels:
        app: calc-api
    spec:
      containers:
        - name: calc-api
          image: calc-api:v1
`,
			wantErr:     true,
			wantMessage: "不支持的 operator",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := ValidateDeploymentTemplateContent(tc.content)
			if !tc.wantErr {
				if err != nil {
					t.Fatalf("期望校验通过，实际错误: %v", err)
				}
				return
			}
			if err == nil {
				t.Fatal("期望校验失败，实际通过（脏模板会入库）")
			}
			if !strings.Contains(err.Error(), tc.wantMessage) {
				t.Fatalf("错误 = %q, 应包含 %q", err.Error(), tc.wantMessage)
			}
		})
	}
}

// TestValidateDeploymentTemplateContent_MultiDocPinpointsDocument 保证多文档模板的
// 报错能指到具体段落，否则用户在一大段 YAML 里找不到问题。
func TestValidateDeploymentTemplateContent_MultiDocPinpointsDocument(t *testing.T) {
	content := `apiVersion: v1
kind: ConfigMap
metadata:
  name: cfg
---
apiVersion: apps/v1
kind: Deployment
metadata:
  name: calc-api
spec:
  template:
    metadata:
      labels:
        app: calc-api
`

	err := ValidateDeploymentTemplateContent(content)
	if err == nil {
		t.Fatal("期望校验失败")
	}
	if !strings.Contains(err.Error(), "第 2 段") {
		t.Fatalf("错误 = %q, 应指出是第 2 段", err.Error())
	}
}
