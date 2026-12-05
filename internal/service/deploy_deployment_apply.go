package service

import (
	"fmt"
	"strconv"
	"time"

	"github.com/ZebraOps/zebra-cicd/internal/model"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

// 部署清单的 Deployment 处理：**原样提交模板**，只做三件必要的事。
//
// 为什么不再手搓 ApplyConfiguration：
// 旧实现只把 名字/镜像/端口/envFrom/副本数/selector 拼进 ApplyConfiguration，
// 模板里写的 resources、readinessProbe、livenessProbe、env、volumes、securityContext
// 全部被悄悄丢掉——集群里跑的还是老值。实测：模板写 requests.cpu=200m，
// 部署后 Pod 仍是 10m，查了半天才发现是这个函数只提交了部分字段。
//
// 现在改成把模板对象本身（unstructured）做 SSA，模板写什么就提交什么。
func (s *DeployService) prepareDeploymentObject(obj *unstructured.Unstructured, task *model.DeployTask) (*unstructured.Unstructured, error) {
	// 先收敛成 JSON 原生类型：yaml.v2 解析出来的 int 会被 DeepCopy 拒绝，
	// 直接 panic（不是返回错误），调用方根本没法处理。
	obj = &unstructured.Unstructured{Object: toJSONCompatibleMap(obj.Object)}
	out := obj.DeepCopy()

	ns := out.GetNamespace()
	name := out.GetName()
	if ns == "" {
		ns = nsOrDefault(ns, task)
		out.SetNamespace(ns)
	}

	// selector 必填：模板缺了直接给可定位的错误，而不是 nil pointer panic
	selector, found, err := unstructured.NestedMap(out.Object, "spec", "selector")
	if err != nil || !found || len(selector) == 0 {
		return nil, fmt.Errorf("Deployment %s/%s 模板缺少 spec.selector：Deployment 必须显式声明选择器（matchLabels 或 matchExpressions）", ns, name)
	}

	containers, _, err := unstructured.NestedSlice(out.Object, "spec", "template", "spec", "containers")
	if err != nil {
		return nil, fmt.Errorf("Deployment %s/%s 的 containers 字段格式错误: %v", ns, name, err)
	}
	for i := range containers {
		c, ok := containers[i].(map[string]interface{})
		if !ok {
			continue
		}
		image, _ := c["image"].(string)
		switch {
		case task.ImageTag != "":
			c["image"] = replaceImageTag(image, task.ImageTag)
		case task.ImageDigest != "":
			c["image"] = replaceImageDigest(image, task.ImageDigest)
		}
		containers[i] = c
	}
	if err := unstructured.SetNestedSlice(out.Object, containers, "spec", "template", "spec", "containers"); err != nil {
		return nil, err
	}

	// 副本数没写时默认 1（模板通常由参数模板给 {{REPLICAS}}，兜底避免 0 副本）
	if _, found, _ := unstructured.NestedInt64(out.Object, "spec", "replicas"); !found {
		_ = unstructured.SetNestedField(out.Object, int64(1), "spec", "replicas")
	}

	// 部署留痕：注解会带到 Pod 上，kubectl describe / 平台 Pod 列表都能看到
	ann, _, _ := unstructured.NestedStringMap(out.Object, "spec", "template", "metadata", "annotations")
	if ann == nil {
		ann = map[string]string{}
	}
	if task.ImageTag != "" {
		ann["zebraops.io/image-tag"] = task.ImageTag
	}
	if task.ImageDigest != "" {
		ann["zebraops.io/image-digest"] = task.ImageDigest
	}
	ann["zebraops.io/deployed-at"] = time.Now().Format(time.RFC3339)
	if task.ID > 0 {
		ann["zebraops.io/deploy-task"] = strconv.Itoa(int(task.ID))
	}
	if err := unstructured.SetNestedStringMap(out.Object, ann, "spec", "template", "metadata", "annotations"); err != nil {
		return nil, err
	}

	return out, nil
}
