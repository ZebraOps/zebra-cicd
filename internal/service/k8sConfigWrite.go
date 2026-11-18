package service

import (
	"context"
	"fmt"
	"sort"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// ConfigChange 一次变更的差异（**只回键名，不回值**）
type ConfigChange struct {
	DryRun  bool     `json:"dry_run"`
	Added   []string `json:"added"`
	Updated []string `json:"updated"`
	Removed []string `json:"removed"`
	Applied bool     `json:"applied"`
	Message string   `json:"message"`
}

func diffKeys(old map[string][]byte, new map[string]string) (added, updated []string) {
	for k, v := range new {
		prev, ok := old[k]
		switch {
		case !ok:
			added = append(added, k)
		case string(prev) != v:
			updated = append(updated, k)
		}
	}
	sort.Strings(added)
	sort.Strings(updated)
	return
}

// UpdateConfigMap 覆盖式更新 ConfigMap 的 data。
// data 里没有的键会被**删除**——这是覆盖语义，前端提交的是完整内容。
func (s *K8SService) UpdateConfigMap(clusterID uint, namespace, name string, data map[string]string, dryRun bool) (*ConfigChange, error) {
	return s.UpdateConfigMapFull(clusterID, namespace, name, data, nil, dryRun, "")
}

// UpdateConfigMapFull 同 UpdateConfigMap，另外支持 binaryData 与「谁改的」。
// binary 为 nil 表示不动二进制内容；为空 map 表示清空（前端传 {} 才清空）。
func (s *K8SService) UpdateConfigMapFull(clusterID uint, namespace, name string,
	data map[string]string, binary map[string][]byte, dryRun bool, operator string) (*ConfigChange, error) {
	cs, err := s.clientset(clusterID)
	if err != nil {
		return nil, err
	}
	cm, err := cs.CoreV1().ConfigMaps(namespace).Get(context.Background(), name, metav1.GetOptions{})
	if err != nil {
		return nil, fmt.Errorf("获取 ConfigMap %s 失败: %w", name, err)
	}
	old := map[string][]byte{}
	for k, v := range cm.Data {
		old[k] = []byte(v)
	}
	added, updated := diffKeys(old, data)
	removed := []string{}
	for k := range cm.Data {
		if _, ok := data[k]; !ok {
			removed = append(removed, k)
		}
	}
	sort.Strings(removed)

	ch := &ConfigChange{DryRun: dryRun, Added: added, Updated: updated, Removed: removed}
	if len(added)+len(updated)+len(removed) == 0 {
		ch.Message = "内容没有变化"
		return ch, nil
	}

	// 改之前先拍快照：k8s 没有历史版本，改错了只能靠这份
	if !dryRun {
		s.Snapshot(clusterID, "configmap", namespace, name, operator, "update", cm.Data, cm.BinaryData)
	}

	cm.Data = data
	if binary != nil {
		cm.BinaryData = binary
	}
	opts := metav1.UpdateOptions{}
	if dryRun {
		opts.DryRun = []string{metav1.DryRunAll}
	}
	if _, err := cs.CoreV1().ConfigMaps(namespace).Update(context.Background(), cm, opts); err != nil {
		return nil, fmt.Errorf("更新 ConfigMap 失败: %w", err)
	}
	ch.Applied = !dryRun
	if dryRun {
		ch.Message = "校验通过（集群侧 DryRun，未落盘）"
	} else {
		ch.Message = "已更新"
	}
	return ch, nil
}

// UpdateSecret 按键更新 Secret：set 里的键写入（值按 base64 编码后存），remove 里的键删除。
// 值只进不出——返回值里没有任何内容，只有键名。
func (s *K8SService) UpdateSecret(clusterID uint, namespace, name string, set map[string]string, remove []string, dryRun bool, operator ...string) (*ConfigChange, error) {
	op := ""
	if len(operator) > 0 {
		op = operator[0]
	}
	cs, err := s.clientset(clusterID)
	if err != nil {
		return nil, err
	}
	sec, err := cs.CoreV1().Secrets(namespace).Get(context.Background(), name, metav1.GetOptions{})
	if err != nil {
		return nil, fmt.Errorf("获取 Secret %s 失败: %w", name, err)
	}
	plain := map[string]string{}
	for k, v := range sec.Data {
		plain[k] = string(v)
	}
	added, updated := diffKeys(sec.Data, set)

	ch := &ConfigChange{DryRun: dryRun, Added: added, Updated: updated, Removed: []string{}}
	for _, k := range remove {
		if _, ok := sec.Data[k]; ok {
			ch.Removed = append(ch.Removed, k)
		}
	}
	sort.Strings(ch.Removed)
	if len(added)+len(updated)+len(ch.Removed) == 0 {
		ch.Message = "内容没有变化"
		return ch, nil
	}

	if !dryRun {
		s.Snapshot(clusterID, "secret", namespace, name, op, "update", nil, sec.Data)
	}
	if sec.Data == nil {
		sec.Data = map[string][]byte{}
	}
	for k, v := range set {
		if v == "" {
			// 空值一律拒绝：否则会出现「键在、值为空」的 Secret，
			// 应用读到的空口令比读不到更危险
			return nil, fmt.Errorf("键 %s 的值为空，已拒绝（如需删除该键请用删除操作）", k)
		}
		sec.Data[k] = []byte(v)
	}
	for _, k := range ch.Removed {
		delete(sec.Data, k)
	}

	opts := metav1.UpdateOptions{}
	if dryRun {
		opts.DryRun = []string{metav1.DryRunAll}
	}
	if _, err := cs.CoreV1().Secrets(namespace).Update(context.Background(), sec, opts); err != nil {
		return nil, fmt.Errorf("更新 Secret 失败: %w", err)
	}
	ch.Applied = !dryRun
	if dryRun {
		ch.Message = "校验通过（集群侧 DryRun，未落盘）"
	} else {
		ch.Message = "已更新"
	}
	return ch, nil
}
