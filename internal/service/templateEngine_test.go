package service

import (
	"strings"
	"testing"
)

// 条件段：{{#IF KEY}}...{{/IF}}
// 用途是「HPA / Ingress 这类整块资源」的开关，值关掉时整段不该出现在渲染结果里。
func TestRenderTemplateConditionalSections(t *testing.T) {
	content := "a: 1\n{{#IF ENABLE_HPA}}\nkind: HorizontalPodAutoscaler\nmin: {{HPA_MIN}}\n{{/IF}}\nb: {{REPLICAS}}\n"

	t.Run("开关为 true 时保留整段并继续替换内部占位符", func(t *testing.T) {
		out, missing := RenderTemplate(content, map[string]string{
			"ENABLE_HPA": "true", "HPA_MIN": "2", "REPLICAS": "3",
		})
		if !strings.Contains(out, "kind: HorizontalPodAutoscaler") || !strings.Contains(out, "min: 2") {
			t.Fatalf("应保留 HPA 段并替换内部占位符，实际:\n%s", out)
		}
		if strings.Contains(out, "{{") || len(missing) != 0 {
			t.Fatalf("不该有未解析占位符: %v\n%s", missing, out)
		}
	})

	t.Run("开关为 false 时整段消失", func(t *testing.T) {
		out, _ := RenderTemplate(content, map[string]string{
			"ENABLE_HPA": "false", "HPA_MIN": "2", "REPLICAS": "3",
		})
		if strings.Contains(out, "HorizontalPodAutoscaler") {
			t.Fatalf("关闭时不应出现 HPA:\n%s", out)
		}
		if !strings.Contains(out, "b: 3") {
			t.Fatalf("段外内容应保留:\n%s", out)
		}
	})

	t.Run("开关缺省（没配参数）视为关闭", func(t *testing.T) {
		out, _ := RenderTemplate(content, map[string]string{"REPLICAS": "1"})
		if strings.Contains(out, "HorizontalPodAutoscaler") {
			t.Fatalf("缺省应视为关闭:\n%s", out)
		}
	})
}

// 占位符值里的中文能进 YAML 字符串，但不能进 label —— 这条规则由 ENV_CODE 承担，
// 这里只钉住「ENV_CODE 与 ENV_NAME 是两个变量」这个约定。
func TestRenderTemplateEnvNameVsCode(t *testing.T) {
	out, _ := RenderTemplate("name: {{ENV_NAME}}\nlabel: {{ENV_CODE}}", map[string]string{
		"ENV_NAME": "开发环境", "ENV_CODE": "dev",
	})
	if !strings.Contains(out, "label: dev") || !strings.Contains(out, "name: 开发环境") {
		t.Fatalf("ENV_NAME/ENV_CODE 替换不正确:\n%s", out)
	}
}

// {{#ELSE}}：真值走前半段，假值走后半段
func TestRenderTemplateConditionalElse(t *testing.T) {
	content := "{{#IF ENABLE_HPA}}有HPA{{#ELSE}}无HPA{{/IF}}"
	if out, _ := RenderTemplate(content, map[string]string{"ENABLE_HPA": "true"}); out != "有HPA" {
		t.Fatalf("真值应走 then 分支，实际 %q", out)
	}
	if out, _ := RenderTemplate(content, map[string]string{"ENABLE_HPA": "false"}); out != "无HPA" {
		t.Fatalf("假值应走 else 分支，实际 %q", out)
	}
	if out, _ := RenderTemplate(content, map[string]string{}); out != "无HPA" {
		t.Fatalf("缺省应走 else 分支，实际 %q", out)
	}
}
