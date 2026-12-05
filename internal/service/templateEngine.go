package service

import (
	"os"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/ZebraOps/zebra-cicd/internal/model"
	"go.uber.org/zap"
)

// 模板占位符引擎 v2
//
// v1 只有 4 个硬编码占位符（PROJECT_NAME / NAMESPACE / IMAGE_TAG / ENV_NAME），
// 且 ENV_NAME 渲染成 "env-2" 这种假值——模板里 registry、镜像名、端口、资源全被写死，
// 一套模板只能服务一个仓库。
//
// v2 的规则：
//   - 语法 `{{KEY}}`，字母数字下划线；大小写不敏感（按大写查表）
//   - 值来自「内置变量 + 参数模板」合并后的表
//   - 渲染后仍存在的占位符会被收集出来，由调用方决定阻断还是告警
var placeholderRe = regexp.MustCompile(`\{\{\s*([A-Za-z0-9_]+)\s*\}\}`)

// 条件段：{{#IF KEY}} ... {{/IF}}。值为空 / false / 0 / no / off 时整段不渲染。
// 用途：HPA、Ingress 这类「要么整块有、要么整块没有」的资源，不该逼用户复制两份模板。
// 支持 {{#ELSE}}：{{#IF KEY}}A{{#ELSE}}B{{/IF}}，KEY 为真渲染 A，否则渲染 B。
//
// **支持嵌套**（2026-11-18）：原来用一条非贪婪正则，`{{#IF A}}{{#IF B}}x{{/IF}}{{/IF}}`
// 会先匹配到内层的 `{{/IF}}`，把外层块切断——渲染出来的 YAML 结构是错的，而且不报错。
// 现在改成「按深度找配对」的扫描器，任意层嵌套都能正确解析。
var (
	ifOpenRe  = regexp.MustCompile(`\{\{#IF\s+([A-Za-z0-9_]+)\s*\}\}`)
	ifCloseRe = regexp.MustCompile(`\{\{/IF\}\}`)
	elseRe    = regexp.MustCompile(`\{\{#ELSE\}\}`)
)

// renderConditionals 逐块渲染条件段（支持嵌套、ELSE、多个并列块）
func renderConditionals(content string, vars map[string]string) string {
	// 层数上限：防止模板里写错配对导致死循环
	for depth := 0; depth < 32; depth++ {
		loc := ifOpenRe.FindStringIndex(content)
		if loc == nil {
			return content
		}
		key := strings.ToUpper(ifOpenRe.FindStringSubmatch(content[loc[0]:loc[1]])[1])

		// 从 #IF 之后开始按深度找配对的 {{/IF}}
		rest := content[loc[1]:]
		depthLevel, i := 1, 0
		closeAt := -1
		for {
			o := ifOpenRe.FindStringIndex(rest[i:])
			c := ifCloseRe.FindStringIndex(rest[i:])
			if c == nil {
				// 没有闭合标签：整段原样保留，交给后面的占位符替换（不要让模板静默丢内容）
				return content
			}
			if o != nil && o[0] < c[0] {
				depthLevel++
				i += o[1]
				continue
			}
			depthLevel--
			if depthLevel == 0 {
				closeAt = i + c[0]
				break
			}
			i += c[1]
		}

		inner := rest[:closeAt]
		after := rest[closeAt+len("{{/IF}}"):]

		// 只切分**本层**第一个 #ELSE（内层的 #ELSE 属于内层，不能拿来切外层）
		thenPart, elsePart := inner, ""
		if e := topLevelElse(inner); e >= 0 {
			m := elseRe.FindStringIndex(inner[e:])
			thenPart = inner[:e]
			elsePart = inner[e+m[1]:]
		}

		chosen := elsePart
		if truthy(vars[key]) {
			chosen = thenPart
		}
		content = content[:loc[0]] + renderConditionals(chosen, vars) + after
	}
	return content
}

// topLevelElse 返回本层第一个 #ELSE 的起始下标（-1 表示没有）。
// 内层的 #ELSE 会被跳过，否则外层会被内层的 ELSE 切开。
func topLevelElse(inner string) int {
	depthLevel := 0
	i := 0
	for {
		o := ifOpenRe.FindStringIndex(inner[i:])
		c := ifCloseRe.FindStringIndex(inner[i:])
		e := elseRe.FindStringIndex(inner[i:])
		// 取三者里最靠前的那个
		best, kind := -1, ""
		for _, cand := range []struct {
			idx []int
			k   string
		}{{o, "open"}, {c, "close"}, {e, "else"}} {
			if cand.idx != nil && (best < 0 || cand.idx[0] < best) {
				best, kind = cand.idx[0], cand.k
			}
		}
		if best < 0 {
			return -1
		}
		switch kind {
		case "open":
			depthLevel++
		case "close":
			depthLevel--
		case "else":
			if depthLevel == 0 {
				return i + best
			}
		}
		i += best + 1
	}
}

// RenderTemplate 渲染模板，返回结果与「没有值的占位符」列表（去重、按名排序）。
// 未解析的占位符保持原样，便于在预览里一眼看到是哪个没配。
func RenderTemplate(content string, vars map[string]string) (string, []string) {
	// 先处理条件段：块内还可以有普通占位符，后面统一替换
	content = renderConditionals(content, vars)

	missing := map[string]struct{}{}
	out := placeholderRe.ReplaceAllStringFunc(content, func(m string) string {
		sub := placeholderRe.FindStringSubmatch(m)
		key := strings.ToUpper(sub[1])
		// 有键就算已解析：值为空串是合法的（例如未构建时的 IMAGE_TAG）
		if v, ok := vars[key]; ok {
			return v
		}
		missing[key] = struct{}{}
		return m
	})
	list := make([]string, 0, len(missing))
	for k := range missing {
		list = append(list, k)
	}
	sort.Strings(list)
	return out, list
}

// PlaceholdersOf 列出模板里用到的所有占位符（模板编辑器用来提示"这个模板需要哪些变量"）。
func PlaceholdersOf(content string) []string {
	seen := map[string]struct{}{}
	for _, m := range placeholderRe.FindAllStringSubmatch(content, -1) {
		seen[strings.ToUpper(m[1])] = struct{}{}
	}
	out := make([]string, 0, len(seen))
	for k := range seen {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// BuildDeployVars 组装一次发布可用的变量表。
//
// 内置变量（运行时注入，参数模板不能覆盖）：
//
//	PROJECT_NAME / PROJECT_CODE  项目英文标识（沿用 v1 语义：老模板拿它当 k8s 资源名）
//	PROJECT_CNAME                项目中文名
//	PROJECT_REPO_URL             仓库地址
//	APP_NAME / APP_CODE          应用英文标识（k8s 资源名用它）
//	APP_CNAME                    应用中文名
//	ENV_NAME / ENV_ID            环境真名（v1 是 env-<id> 假值）
//	NAMESPACE / CLUSTER_NAME     部署目标
//	REGISTRY                     镜像仓库地址
//	HARBOR_PROJECT / IMAGE_NAME  应用上的镜像归属
//	IMAGE_REPO                   拼好的完整仓库（registry/project/name）
//	IMAGE_TAG / IMAGE_DIGEST     本次发布版本
//	DEPLOY_TASK_ID / DEPLOYED_AT 本次任务（写进注解留痕）
//	SERVICE_PORT / HEALTH_PATH / HEALTH_TYPE  应用端口与探活
// 探针默认值：标准部署模板引用了这 10 个键。参数档里没配（老项目、自定义档）时
// 用这里的默认值补上，否则渲染出来的清单里是一堆没解析的 {{LIVENESS_...}}，
// 预览一片红、部署直接失败。
var probeDefaults = map[string]string{
	"LIVENESS_INITIAL_DELAY":  "300",
	"LIVENESS_PERIOD":         "5",
	"LIVENESS_TIMEOUT":        "2",
	"LIVENESS_FAILURE":        "10",
	"LIVENESS_SUCCESS":        "1",
	"READINESS_INITIAL_DELAY": "30",
	"READINESS_PERIOD":        "5",
	"READINESS_TIMEOUT":       "2",
	"READINESS_FAILURE":       "10",
	"READINESS_SUCCESS":       "1",
}

// fillProbeDefaults 只补缺失的键，不动参数档里已经给的值。
func fillProbeDefaults(vars map[string]string) {
	for k, v := range probeDefaults {
		if _, ok := vars[k]; !ok {
			vars[k] = v
		}
	}
}

func (s *DeployService) BuildDeployVars(task *model.DeployTask) map[string]string {
	vars := map[string]string{}

	// 项目（仓库）。查不到时保留 v1 的兜底名，避免老模板渲染出空资源名
	repoID := uint(0)
	if repo, err := s.repoForTask(task); err == nil {
		repoID = repo.ID
		// PROJECT_NAME 保持 v1 语义（英文标识），老模板把它当资源名用，换成中文会直接非法
		vars["PROJECT_NAME"] = repo.EName
		vars["PROJECT_CODE"] = repo.EName
		vars["PROJECT_CNAME"] = repo.CName
		vars["PROJECT_REPO_URL"] = repo.RepoURL
		if repo.DefaultBranch != "" {
			vars["DEFAULT_BRANCH"] = repo.DefaultBranch
		}
		if repo.RepoBuildPath != "" {
			vars["BUILD_PATH"] = repo.RepoBuildPath
		}
	} else {
		fallback := "calc-api-project-" + strconv.FormatUint(uint64(task.ProjectID), 10)
		vars["PROJECT_NAME"] = fallback
		vars["PROJECT_CODE"] = fallback
	}

	// 应用
	var app model.Application
	if err := s.db.First(&app, task.ProjectID).Error; err == nil {
		vars["APP_CODE"] = app.EName
		vars["APP_NAME"] = app.EName
		vars["APP_CNAME"] = app.CName
		if app.HarborProject != "" {
			vars["HARBOR_PROJECT"] = app.HarborProject
		}
		if app.ImageName != "" {
			vars["IMAGE_NAME"] = app.ImageName
		}
		// 应用没配端口/探活路径时给默认值：标准模板的探针要 port + path，
		// 留空会让 {{SERVICE_PORT}} 变成未解析占位符，预览一片红。
		if app.ListenPort > 0 {
			vars["SERVICE_PORT"] = strconv.Itoa(app.ListenPort)
		} else {
			vars["SERVICE_PORT"] = "3000"
		}
		if app.HealthCheckURL != "" {
			vars["HEALTH_PATH"] = app.HealthCheckURL
		} else {
			vars["HEALTH_PATH"] = "/healthy"
		}
		if app.HealthCheckType != "" {
			vars["HEALTH_TYPE"] = app.HealthCheckType
		}
	}

	// 环境：查不到时回退 v1 的 env-<id>，老模板的 label 才不会变空
	// ENV_NAME 是给人看的（中文），ENV_CODE 是给 k8s 用的（只能 ASCII）。
	// 把中文名写进 label/name 会被 API Server 直接拒：实测 dry-run 报
	// "spec.template.labels: Invalid value: 开发环境"，标准模板必须用 ENV_CODE。
	var env model.Environment
	if err := s.db.First(&env, task.EnvID).Error; err == nil && env.Name != "" {
		vars["ENV_NAME"] = env.Name
		if env.Type != "" {
			vars["ENV_CODE"] = env.Type
		}
	}
	if _, ok := vars["ENV_NAME"]; !ok {
		vars["ENV_NAME"] = "env-" + strconv.FormatUint(uint64(task.EnvID), 10)
	}
	if _, ok := vars["ENV_CODE"]; !ok {
		vars["ENV_CODE"] = "env-" + strconv.FormatUint(uint64(task.EnvID), 10)
	}
	vars["ENV_ID"] = strconv.FormatUint(uint64(task.EnvID), 10)

	// 部署目标
	// 这几个键始终存在（值可能为空）：空值是「这次没有」而不是「模板写错了」，
	// 只有模板引用了根本不存在的键才算未解析。
	vars["NAMESPACE"] = task.K8sNamespace
	vars["DEPLOYMENT_NAME"] = task.DeploymentName
	vars["CLUSTER_NAME"] = ""
	vars["IMAGE_TAG"] = task.ImageTag
	vars["IMAGE_DIGEST"] = task.ImageDigest
	if task.K8sClusterID > 0 {
		var cluster model.K8SCluster
		if err := s.db.First(&cluster, task.K8sClusterID).Error; err == nil {
			vars["CLUSTER_NAME"] = cluster.Name
		}
	}

	// 镜像：任务上的值优先（发布时解析出来的），没有就用应用配置
	project := task.HarborProject
	if project == "" {
		project = vars["HARBOR_PROJECT"]
	}
	imageName := task.ImageName
	if imageName == "" {
		imageName = vars["IMAGE_NAME"]
	}
	// 镜像仓库有两个地址：
	//   推送地址（cfg.HarborURL，CI/Jenkins 用）
	//   拉取地址（集群内可达，部署清单用）——容器网络里的 pod 解析不了宿主机 IP/网关域名
	pushRegistry := ""
	if s.cfg != nil {
		pushRegistry = strings.TrimSuffix(s.cfg.HarborURL, "/")
	}
	registry := s.pullRegistry(pushRegistry)
	if pushRegistry != "" {
		// 构建机（Jenkins 用宿主机 docker daemon）推送地址可能和平台/集群都不同，
		// 例如本地：平台 zebra-registry:5000、构建 localhost:5000、集群 172.19.0.1:5000
		vars["REGISTRY_PUSH"] = s.pushRegistry(pushRegistry)
	}
	if registry != "" {
		vars["REGISTRY"] = registry
	}
	if project != "" {
		vars["HARBOR_PROJECT"] = project
	}
	if imageName != "" {
		vars["IMAGE_NAME"] = imageName
	}
	if registry != "" && project != "" && imageName != "" {
		vars["IMAGE_REPO"] = registry + "/" + project + "/" + imageName
	} else if project != "" && imageName != "" {
		vars["IMAGE_REPO"] = project + "/" + imageName
	}
	if task.ImageTag != "" {
		vars["IMAGE_TAG"] = task.ImageTag
	}
	if task.ImageDigest != "" {
		vars["IMAGE_DIGEST"] = task.ImageDigest
	}
	// 预览时没有任务 ID，给 0 而不是留空——否则注解里会出现 {{DEPLOY_TASK_ID}}，
	// 预览看着像「模板有问题」，实际只是还没建任务。
	vars["DEPLOY_TASK_ID"] = "0"
	if task.ID > 0 {
		vars["DEPLOY_TASK_ID"] = strconv.FormatUint(uint64(task.ID), 10)
	}
	vars["DEPLOYED_AT"] = time.Now().Format(time.RFC3339)
	if task.GitRef != "" {
		vars["BRANCH"] = task.GitRef
	}

	// 参数模板（项目 → 应用 → 环境覆盖）只填空缺：内置变量优先级更高，
	// 免得模板作者用参数把镜像或命名空间改掉。
	for k, v := range s.deploymentParams(repoID, task.ProjectID, task.EnvID) {
		if _, exists := vars[k]; !exists {
			vars[k] = v
		}
	}
	fillProbeDefaults(vars)

	return vars
}

// renderTemplateV2 用变量表渲染，并把未解析的占位符打到日志。
// 现在先告警不阻断（老模板依赖的行为不变），P2 标准模板上线后改为阻断。
func (s *DeployService) renderTemplateV2(content string, vars map[string]string, scope string) string {
	out, missing := RenderTemplate(content, vars)
	if len(missing) > 0 {
		zap.S().Warnf("%s: 模板里有 %d 个占位符没有值：%s", scope, len(missing), strings.Join(missing, ", "))
	}
	return out
}

// normalizeTemplateNewlines 把「字面量反斜杠 n / r」与真实 CRLF 统一成 LF。
// 预览和真实发布必须走同一套归一化，否则预览看着对、发布会不一样。
func (s *DeployService) normalizeTemplateNewlines(content string) string {
	lineBreak := string(rune(10))
	carriageReturn := string(rune(13))
	backslash := string(rune(92))
	out := content
	out = strings.ReplaceAll(out, backslash+backslash+"n", lineBreak)
	out = strings.ReplaceAll(out, backslash+"n", lineBreak)
	out = strings.ReplaceAll(out, backslash+backslash+"r", lineBreak)
	out = strings.ReplaceAll(out, backslash+"r"+backslash+"n", lineBreak)
	out = strings.ReplaceAll(out, backslash+"r", lineBreak)
	out = strings.ReplaceAll(out, carriageReturn+lineBreak, lineBreak)
	out = strings.ReplaceAll(out, carriageReturn, lineBreak)
	return out
}

// pullRegistry 选「部署清单里该用的 registry 地址」。
//
// 优先级：镜像仓库表里配的 pull_url → 环境变量 ZEBRA_REGISTRY_PULL → 推送地址。
// 存在意义：本地这套是 172.19.0.1:5000（宿主机）推送、集群里却要跑 zebra-registry:5000，
// 一个字段撑不住两种视角；不分开就只能每次手改模板。
func (s *DeployService) pullRegistry(push string) string {
	if v := strings.TrimSpace(os.Getenv("ZEBRA_REGISTRY_PULL")); v != "" {
		return strings.TrimSuffix(v, "/")
	}
	if push == "" {
		return ""
	}
	var repos []model.ImageRepository
	if err := s.db.Find(&repos).Error; err == nil {
		for _, r := range repos {
			if strings.TrimSuffix(r.URL, "/") == push && strings.TrimSpace(r.PullURL) != "" {
				return strings.TrimSuffix(strings.TrimSpace(r.PullURL), "/")
			}
		}
	}
	return push
}

// truthy 判断条件段的开关值：空、false、0、no、off 都算关。
func truthy(v string) bool {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "", "false", "0", "no", "off", "disable", "disabled":
		return false
	}
	return true
}

// pushRegistry 构建推送地址：镜像仓库的 push_url → 平台地址。
func (s *DeployService) pushRegistry(platform string) string {
	var repos []model.ImageRepository
	if err := s.db.Find(&repos).Error; err == nil {
		for _, r := range repos {
			if strings.TrimSuffix(r.URL, "/") == platform && strings.TrimSpace(r.PushURL) != "" {
				return strings.TrimSuffix(strings.TrimSpace(r.PushURL), "/")
			}
		}
	}
	return platform
}

// StripConditionMarkers 摘掉条件段标记但保留块内容（含 ELSE 两个分支）。
//
// 给「模板合法性校验」用：校验阶段要看结构是否成立，不该因为某个开关是关的
// 就判整块缺失。关掉时的合法性由渲染预览负责。
func StripConditionMarkers(content string) string {
	content = ifOpenRe.ReplaceAllString(content, "")
	content = elseRe.ReplaceAllString(content, "")
	content = ifCloseRe.ReplaceAllString(content, "")
	return content
}
