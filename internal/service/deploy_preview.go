package service

import (
	"fmt"
	"strings"

	"github.com/ZebraOps/zebra-cicd/internal/model"
	"gopkg.in/yaml.v2"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

// PreviewRequest 发布前预览：这次发布会把集群里的东西改成什么样。
type PreviewRequest struct {
	ProjectID      uint   `json:"project_id"`
	EnvID          uint   `json:"env_id"`
	K8sClusterID   uint   `json:"k8s_cluster_id"`
	K8sNamespace   string `json:"k8s_namespace"`
	DeploymentName string `json:"deployment_name"`
	// ImageTag 留空表示「本次构建的产物」，预览里显示成 <新构建>
	ImageTag string `json:"image_tag"`
}

type PreviewResult struct {
	Changes  []ResourceChange `json:"changes"`
	Warnings []string         `json:"warnings"`
	// Manifest 渲染后的最终 YAML：改模板前先看这个，比等发布失败再回滚便宜得多
	Manifest string `json:"manifest"`
	// Unresolved 没有值的占位符（模板里写了但变量表里没有）
	Unresolved []string `json:"unresolved"`
	// 预览用的 tag（留空时是占位值 preview）
	PrerenderedTag string `json:"preview_tag"`
}

// previewTag 干跑用的占位 tag：不能带尖括号之类的非法字符，否则 k8s 会因为镜像名不合法直接报错，
// 那样预览失败原因就变成"我们的占位符不合法"，误导人。
const previewTag = "preview"

// PreviewDeployment 渲染部署模板 + 对 Deployment 做服务端 dry-run，
// 返回「将新建/更新哪些资源、镜像从什么变成什么」。
//
// 为什么不做成"apply 完再回滚"：那会真的改集群。dry-run 由 API Server 完整校验
// （命名空间、selector、字段合法性）但不落库，和真实提交走同一条 Apply 路径。
func (s *DeployService) PreviewDeployment(req PreviewRequest) (*PreviewResult, error) {
	if req.ProjectID == 0 || req.EnvID == 0 {
		return nil, fmt.Errorf("应用与环境必填")
	}

	var app model.Application
	if err := s.db.First(&app, req.ProjectID).Error; err != nil {
		return nil, fmt.Errorf("应用不存在: %w", err)
	}
	var env model.Environment
	if err := s.db.First(&env, req.EnvID).Error; err != nil {
		return nil, fmt.Errorf("环境不存在: %w", err)
	}

	// 集群/命名空间：优先请求参数，其次部署配置
	clusterID := req.K8sClusterID
	namespace := req.K8sNamespace
	if cfg := s.deployConfigFor(req.ProjectID, req.EnvID); cfg != nil {
		if clusterID == 0 && cfg.K8sClusterID != nil {
			clusterID = *cfg.K8sClusterID
		}
		if namespace == "" {
			namespace = cfg.K8sNamespace
		}
	}
	if clusterID == 0 {
		return nil, fmt.Errorf("没有指定 K8s 集群：请先选择集群，或在「应用管理」的部署配置里配好")
	}
	if namespace == "" {
		namespace = "default"
	}

	var cluster model.K8SCluster
	if err := s.db.First(&cluster, clusterID).Error; err != nil {
		return nil, fmt.Errorf("K8s 集群不存在: %w", err)
	}

	repo, err := s.repoForTask(&model.DeployTask{ProjectID: req.ProjectID})
	if err != nil {
		return nil, err
	}
	tpl, err := s.deploymentTemplateForTask(&model.DeployTask{ProjectID: req.ProjectID, EnvID: req.EnvID, ImageTag: previewTag}, repo)
	if err != nil {
		return nil, err
	}

	task := &model.DeployTask{
		ProjectID:      req.ProjectID,
		EnvID:          req.EnvID,
		K8sClusterID:   clusterID,
		K8sNamespace:   namespace,
		DeploymentName: req.DeploymentName,
		ImageTag:       previewTag,
	}
	if req.ImageTag != "" {
		task.ImageTag = req.ImageTag
	}

	// 与真实发布同一条渲染路径（v2 引擎），只是把 tag 换成 preview
	renderedRaw, unresolved := RenderTemplate(s.normalizeTemplateNewlines(tpl.Content), s.BuildDeployVars(task))
	rendered := renderedRaw
	clientset, err := s.getK8sClientByCluster(cluster)
	if err != nil {
		return nil, fmt.Errorf("连不上集群 %s: %w", cluster.Name, err)
	}
	// dry-run 也要走 SSA，需要动态客户端（和真实部署同一条 apply 路径）
	dyn, err := s.getDynamicClientByCluster(cluster)
	if err != nil {
		return nil, fmt.Errorf("连不上集群 %s: %w", cluster.Name, err)
	}

	result := &PreviewResult{
		Changes: []ResourceChange{}, Warnings: []string{}, PrerenderedTag: task.ImageTag,
		Manifest: rendered, Unresolved: unresolved,
	}
	if len(unresolved) > 0 {
		result.Warnings = append(result.Warnings,
			fmt.Sprintf("模板里有 %d 个占位符没有值：%s（发布会原样留下 {{X}}，集群会拒绝）",
				len(unresolved), strings.Join(unresolved, ", ")))
	}

	for _, doc := range strings.Split(rendered, "---") {
		if strings.TrimSpace(doc) == "" {
			continue
		}
		var raw map[string]interface{}
		if err := yaml.Unmarshal([]byte(doc), &raw); err != nil {
			return nil, fmt.Errorf("模板渲染结果不是合法 YAML: %v", err)
		}
		raw = s.convertMapToStringKey(raw).(map[string]interface{})
		raw = toJSONCompatibleMap(raw)

		kind := s.safeExtractValue(raw, "kind")
		name := s.extractValueFromMetadata(raw, "name")
		ns := s.extractValueFromMetadata(raw, "namespace")
		if ns == "" {
			ns = namespace
		}
		obj := &unstructured.Unstructured{Object: raw}

		switch kind {
		case "Deployment":
			beforeImage, exists := snapshotDeployment(clientset, ns, name)
			// 预览和真实部署走同一条路径（整份 SSA + dry-run），
			// 否则会出现「预览通过、发布把字段丢了」这种最坑的情况。
			prepared, perr := s.prepareDeploymentObject(obj, task)
			if perr != nil {
				return nil, fmt.Errorf("dry-run 校验失败（%s/%s）: %v", ns, name, perr)
			}
			if dyn == nil {
				return nil, fmt.Errorf("无法创建动态客户端，不能做 dry-run 校验")
			}
			if err := s.applyUnstructured(dyn, prepared, true); err != nil {
				return nil, fmt.Errorf("dry-run 校验失败（%s/%s）: %v", ns, name, err)
			}
			action := "created"
			if exists {
				action = "updated"
			}
			after := previewTag
			if req.ImageTag != "" {
				after = req.ImageTag
			}
			// 展示成完整镜像名，用户才知道"从哪个换成哪个"
			afterImage := replaceImageTag(beforeImage, after)
			if beforeImage == "" {
				afterImage = replaceImageTag(deploymentImageFrom(obj), after)
			}
			if req.ImageTag == "" && afterImage != "" {
				afterImage = strings.TrimSuffix(afterImage, ":"+previewTag) + ":<新构建>"
			}
			result.Changes = append(result.Changes, ResourceChange{
				Kind: "Deployment", Namespace: ns, Name: name,
				Action: action, Before: beforeImage, After: afterImage,
			})
		case "Service", "ConfigMap", "Namespace":
			result.Changes = append(result.Changes, ResourceChange{
				Kind: kind, Namespace: ns, Name: name, Action: "applied",
			})
			result.Warnings = append(result.Warnings,
				fmt.Sprintf("%s %s 只列出、没做 dry-run 校验（目前只有 Deployment 走服务端 dry-run）", kind, name))
		default:
			result.Warnings = append(result.Warnings, fmt.Sprintf("不支持的资源类型: %s（会被忽略）", kind))
		}
	}

	if len(result.Changes) == 0 {
		return nil, fmt.Errorf("部署模板里没有可识别的资源（至少需要一个 Deployment）")
	}
	return result, nil
}

var _ = metav1.DryRunAll
