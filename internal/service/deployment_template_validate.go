package service

import (
	"fmt"
	"strings"

	appsv1 "k8s.io/api/apps/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/yaml"
)

// ValidateDeploymentTemplateContent 在部署模板保存/更新前做结构校验（C10）。
//
// 背景：保存接口原来只把 content 原样入库，缺 spec.selector、或者 selector 与
// spec.template.metadata.labels 对不上的脏模板也能存进去，要等真正部署时才在
// deployService 里失败（C4 的 guard 只能让失败变得可读，救不了已经入库的烂模板）。
// 这里把部署链路真正依赖的关键约束前移到入库前：能解析、至少有一个 Deployment、
// spec.selector 与 spec.template.metadata.labels 都存在且能匹配。
//
// 与部署链路的预处理保持一致，避免把「现在能部署的模板」判成非法：
//   - 历史数据里 content 存的是字面量 "\n"，渲染时才换成真实换行；
//   - {{IMAGE_TAG}} 等占位符在部署前会被替换，未加引号时本身不是合法 YAML，
//     校验前先用中性值替换（占位符可能出现在引号内外，替换值必须在两种情况下都是字符串）。
func ValidateDeploymentTemplateContent(content string) error {
	normalized := normalizeTemplateContentForValidation(content)
	if strings.TrimSpace(normalized) == "" {
		return fmt.Errorf("部署模板内容不能为空")
	}

	// 与 applyYAMLResources 一样按 "---" 切分多文档（同一个模板里可能同时有
	// Namespace/ConfigMap/Service/Deployment），这里只对 Deployment 做结构校验。
	deployments := 0
	for i, doc := range strings.Split(normalized, "---") {
		doc = strings.TrimSpace(doc)
		if doc == "" {
			continue
		}

		var header struct {
			Kind string `json:"kind"`
		}
		if err := yaml.Unmarshal([]byte(doc), &header); err != nil {
			return fmt.Errorf("第 %d 段 YAML 解析失败: %v", i+1, err)
		}
		if !strings.EqualFold(strings.TrimSpace(header.Kind), "Deployment") {
			continue
		}

		var deployment appsv1.Deployment
		if err := yaml.Unmarshal([]byte(doc), &deployment); err != nil {
			return fmt.Errorf("第 %d 段 Deployment 解析失败: %v", i+1, err)
		}
		if err := validateDeploymentSelector(&deployment); err != nil {
			return fmt.Errorf("第 %d 段 %v", i+1, err)
		}
		deployments++
	}

	if deployments == 0 {
		return fmt.Errorf("模板中未找到 kind: Deployment 的资源，部署模板至少需要一个 Deployment")
	}
	return nil
}

// normalizeTemplateContentForValidation 复刻 renderTemplate 的换行/占位符处理，
// 让校验看到的内容和真正部署时解析的内容一致。
func normalizeTemplateContentForValidation(content string) string {
	normalized := strings.ReplaceAll(content, `\n`, "\n")
	normalized = strings.ReplaceAll(normalized, "\r\n", "\n")
	normalized = strings.ReplaceAll(normalized, "\r", "\n")

	// 已知占位符给「像真值」的样本：数字型给 1，字符串型给短词。
	// 只写 4 个的时代已经过去了——参数模板里的 {{REPLICAS}}/{{SERVICE_PORT}} 也得能存。
	known := map[string]string{
		"IMAGE_TAG": "v0", "IMAGE_DIGEST": "sha256:0", "NAMESPACE": "default",
		"PROJECT_NAME": "app", "PROJECT_CODE": "app", "PROJECT_CNAME": "app",
		"APP_NAME": "app", "APP_CODE": "app", "APP_CNAME": "app",
		"ENV_NAME": "env-0", "ENV_CODE": "dev", "ENV_ID": "0", "CLUSTER_NAME": "cluster",
		"REGISTRY": "registry.local", "HARBOR_PROJECT": "proj", "IMAGE_NAME": "img",
		"IMAGE_REPO": "registry.local/proj/img", "DEPLOYMENT_NAME": "app",
		"HEALTH_TYPE": "http", "HEALTH_PATH": "/health", "BUILD_PATH": ".",
		// 数字型：不能加引号，否则 containerPort/replicas 会被判成字符串
		"REPLICAS": "1", "SERVICE_PORT": "8000", "HPA_MIN": "1", "HPA_MAX": "3",
		"HPA_CPU_TARGET": "70", "INITIAL_DELAY": "5", "TIMEOUT_SECONDS": "10",
		// 探针六件套：数字型必须给纯数字样本，否则端口/阈值会被当成字符串判非法
		"LIVENESS_INITIAL_DELAY": "300", "LIVENESS_PERIOD": "5", "LIVENESS_TIMEOUT": "2",
		"LIVENESS_FAILURE": "10", "LIVENESS_SUCCESS": "1",
		"READINESS_INITIAL_DELAY": "30", "READINESS_PERIOD": "5", "READINESS_TIMEOUT": "2",
		"READINESS_FAILURE": "10", "READINESS_SUCCESS": "1",
		// 资源量：必须符合 k8s quantity 正则，否则校验直接判非法
		"CPU_REQUEST": "100m", "CPU_LIMIT": "200m", "MEM_REQUEST": "128Mi", "MEM_LIMIT": "256Mi",
		"DEPLOY_TASK_ID": "0",
	}
	// 条件段标记先摘掉（保留块内容）：校验阶段按「开关打开」检查结构，
	// 关掉时的合法性由渲染预览负责。
	normalized = conditionalRe.ReplaceAllString(normalized, "$2$3")
	for k, v := range known {
		normalized = strings.ReplaceAll(normalized, "{{"+k+"}}", v)
	}
	// 剩下的未知占位符（任意参数模板自定义键）统一替换成短词，
	// 保证「模板能存」和「校验能跑」；是否真有值由渲染预览负责报未解析。
	return placeholderRe.ReplaceAllString(normalized, "x")
}

// validateDeploymentSelector 校验 Deployment 的选择器可用性：
// k8s 侧要求 spec.selector 必填，且必须匹配 spec.template.metadata.labels，
// 否则 Deployment 永远无法收敛到可用副本（部署阶段才会炸）。
func validateDeploymentSelector(deployment *appsv1.Deployment) error {
	name := deployment.Name
	if name == "" {
		name = "<未命名>"
	}

	selector := deployment.Spec.Selector
	if selector == nil {
		return fmt.Errorf("Deployment %q 缺少 spec.selector：Deployment 必须显式声明选择器（matchLabels 或 matchExpressions）", name)
	}
	if len(selector.MatchLabels) == 0 && len(selector.MatchExpressions) == 0 {
		return fmt.Errorf("Deployment %q 的 spec.selector 为空：必须至少声明 matchLabels 或 matchExpressions", name)
	}

	labels := deployment.Spec.Template.Labels
	if len(labels) == 0 {
		return fmt.Errorf("Deployment %q 缺少 spec.template.metadata.labels：Pod 模板必须带标签，否则无法被 spec.selector 选中", name)
	}

	for key, want := range selector.MatchLabels {
		got, ok := labels[key]
		if !ok {
			return fmt.Errorf("Deployment %q 的 spec.selector.matchLabels[%s]=%q 在 spec.template.metadata.labels 中不存在",
				name, key, want)
		}
		if got != want {
			return fmt.Errorf("Deployment %q 的 spec.selector.matchLabels[%s]=%q 与 spec.template.metadata.labels[%s]=%q 不匹配",
				name, key, want, key, got)
		}
	}

	for _, expr := range selector.MatchExpressions {
		if err := validateLabelSelectorRequirement(name, expr, labels); err != nil {
			return err
		}
	}
	return nil
}

// validateLabelSelectorRequirement 校验 matchExpressions 的一条表达式是否能被 Pod 模板标签满足。
func validateLabelSelectorRequirement(deploymentName string, expr metav1.LabelSelectorRequirement, labels map[string]string) error {
	got, exists := labels[expr.Key]

	switch expr.Operator {
	case metav1.LabelSelectorOpIn:
		if !exists || !containsString(expr.Values, got) {
			return fmt.Errorf("Deployment %q 的 spec.selector.matchExpressions[key=%s, operator=In, values=%v] 未被 spec.template.metadata.labels 满足（实际 %q/不存在）",
				deploymentName, expr.Key, expr.Values, got)
		}
	case metav1.LabelSelectorOpNotIn:
		if exists && containsString(expr.Values, got) {
			return fmt.Errorf("Deployment %q 的 spec.selector.matchExpressions[key=%s, operator=NotIn, values=%v] 与 spec.template.metadata.labels[%s]=%q 冲突",
				deploymentName, expr.Key, expr.Values, expr.Key, got)
		}
	case metav1.LabelSelectorOpExists:
		if !exists {
			return fmt.Errorf("Deployment %q 的 spec.selector.matchExpressions[key=%s, operator=Exists] 要求 spec.template.metadata.labels 中存在该键",
				deploymentName, expr.Key)
		}
	case metav1.LabelSelectorOpDoesNotExist:
		if exists {
			return fmt.Errorf("Deployment %q 的 spec.selector.matchExpressions[key=%s, operator=DoesNotExist] 与 spec.template.metadata.labels 中的同名键冲突",
				deploymentName, expr.Key)
		}
	default:
		return fmt.Errorf("Deployment %q 的 spec.selector.matchExpressions 使用了不支持的 operator %q", deploymentName, expr.Operator)
	}
	return nil
}

func containsString(values []string, want string) bool {
	for _, v := range values {
		if v == want {
			return true
		}
	}
	return false
}
