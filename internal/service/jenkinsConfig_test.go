package service

import (
	"strings"
	"testing"

	"github.com/ZebraOps/zebra-cicd/internal/model"
)

// 构建模板的占位符替换 + 构建参数变成 Jenkins 参数。
// 这两件事任一失效，都会表现为「Jenkins 构建成功但打出来的镜像/目录不对」，很难查。
func TestGenerateJobConfigInjectsBuildParams(t *testing.T) {
	svc := &DeployService{}
	tpl := &model.BuildTemplate{
		Name: "web-python-build",
		Pipeline: "pipeline {\n" +
			"  stages { stage('build') { steps {\n" +
			"    sh 'docker build -f {{DOCKERFILE}} -t {{IMAGE_REPO}}:{{IMAGE_TAG}} {{BUILD_PATH}}'\n" +
			"  } } }\n" +
			"}",
	}

	vars := map[string]string{
		"IMAGE_REPO": "registry.local/zebraops/todo",
		"IMAGE_TAG":  "20261111230000",
		"DOCKERFILE": "Dockerfile",
		"BUILD_PATH": "services/api",
	}
	buildParams := map[string]string{"BUILD_PATH": "services/api", "DOCKERFILE": "Dockerfile"}

	xml := svc.generateJobConfig(tpl, "main", "https://git.example.com/p/r.git", "20261111230000", vars, buildParams)

	for _, want := range []string{
		"<name>BUILD_PATH</name>",
		"<defaultValue>services/api</defaultValue>",
		"<name>DOCKERFILE</name>",
		"docker build -f Dockerfile -t registry.local/zebraops/todo:20261111230000 services/api",
		"<name>TARGET_BRANCH</name>",
	} {
		if !strings.Contains(xml, want) {
			t.Fatalf("生成的 config.xml 缺少 %q\n---\n%s", want, xml)
		}
	}
	// 占位符必须全被替换掉，Jenkins 里出现 {{ }} 说明参数没接上
	if strings.Contains(xml, "{{") {
		t.Fatalf("config.xml 里还留着未替换的占位符:\n%s", xml)
	}
}

// 没有构建参数时，不应凭空多出 <name> 段（避免空参数块）
func TestGenerateJobConfigWithoutBuildParams(t *testing.T) {
	svc := &DeployService{}
	tpl := &model.BuildTemplate{Name: "b", Pipeline: "pipeline { agent any }"}
	xml := svc.generateJobConfig(tpl, "main", "https://g/x.git", "t1", nil, nil)
	if strings.Contains(xml, "build param") {
		t.Fatalf("不该出现构建参数定义:\n%s", xml)
	}
}

// CDATA 里出现 XML 非法字符（实测 0x94，来自 GBK/CP1252 误码）时，
// Jenkins 会直接 500「Failed to process config.xml」。生成阶段必须清掉。
func TestGenerateJobConfigStripsInvalidXMLChars(t *testing.T) {
	svc := &DeployService{}
	tpl := &model.BuildTemplate{Name: "b", Pipeline: "pipeline { // 中文”误码\x94\n agent any }"}
	xml := svc.generateJobConfig(tpl, "main", "https://g/x.git", "t1", nil, nil)
	if strings.ContainsRune(xml, 0x94) {
		t.Fatal("生成结果里仍有非法 XML 字符 0x94")
	}
	if !strings.Contains(xml, "agent any") {
		t.Fatal("正常内容不该被清掉")
	}
}
