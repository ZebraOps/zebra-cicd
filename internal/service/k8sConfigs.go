package service

import (
	"context"
	"fmt"
	"sort"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"
)

// ConfigMapItem 列表项（不返回内容，避免一次拉几十 MB）
type ConfigMapItem struct {
	Name      string   `json:"name"`
	Namespace string   `json:"namespace"`
	Keys      []string `json:"keys"`       // 键名（值不返回）
	DataBytes int      `json:"data_bytes"` // 内容总大小，判断是不是塞了大配置
	Age       string   `json:"age"`
}

// SecretItem 列表项：**只给键名，永远不返回值**
type SecretItem struct {
	Name      string   `json:"name"`
	Namespace string   `json:"namespace"`
	Type      string   `json:"type"`
	Keys      []string `json:"keys"`
	Age       string   `json:"age"`
}

// PVCItem 列表项
type PVCItem struct {
	Name         string   `json:"name"`
	Namespace    string   `json:"namespace"`
	Status       string   `json:"status"` // Bound / Pending / Lost
	Capacity     string   `json:"capacity"`
	StorageClass string   `json:"storage_class"`
	AccessModes  []string `json:"access_modes"`
	VolumeName   string   `json:"volume_name"`
	Age          string   `json:"age"`
}

// ConfigMapDetail 详情：ConfigMap 的值可以看（它本来就是明文配置）
type ConfigMapDetail struct {
	Name      string            `json:"name"`
	Namespace string            `json:"namespace"`
	Data      map[string]string `json:"data"`
	Binary    []string          `json:"binary_keys"` // binaryData 的键名
	Age       string            `json:"age"`
}

// SecretDetail 详情：只返回键名与长度，不返回内容
type SecretDetail struct {
	Name      string         `json:"name"`
	Namespace string         `json:"namespace"`
	Type      string         `json:"type"`
	Keys      []string       `json:"keys"`
	KeyBytes  map[string]int `json:"key_bytes"` // 每个键的值长度，用于判断是否为空
	Age       string         `json:"age"`
}

// clientset 取某个集群的 client-go 客户端
func (s *K8SService) clientset(clusterID uint) (*kubernetes.Clientset, error) {
	cluster, err := s.clusterRepo.GetByID(clusterID)
	if err != nil {
		return nil, err
	}
	return s.createK8sClient(cluster)
}

// ListConfigMaps 配置字典列表
func (s *K8SService) ListConfigMaps(clusterID uint, namespace string) ([]ConfigMapItem, error) {
	cs, err := s.clientset(clusterID)
	if err != nil {
		return nil, err
	}
	list, err := cs.CoreV1().ConfigMaps(namespace).List(context.Background(), metav1.ListOptions{})
	if err != nil {
		return nil, fmt.Errorf("获取 ConfigMap 失败: %w", err)
	}
	now := time.Now()
	out := make([]ConfigMapItem, 0, len(list.Items))
	for i := range list.Items {
		cm := &list.Items[i]
		keys := make([]string, 0, len(cm.Data)+len(cm.BinaryData))
		size := 0
		for k, v := range cm.Data {
			keys = append(keys, k)
			size += len(v)
		}
		for k, v := range cm.BinaryData {
			keys = append(keys, k)
			size += len(v)
		}
		sort.Strings(keys)
		out = append(out, ConfigMapItem{
			Name: cm.Name, Namespace: cm.Namespace, Keys: keys, DataBytes: size,
			Age: formatAge(now.Sub(cm.CreationTimestamp.Time)),
		})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

// GetConfigMap 配置字典详情（值可见）
func (s *K8SService) GetConfigMap(clusterID uint, namespace, name string) (*ConfigMapDetail, error) {
	cs, err := s.clientset(clusterID)
	if err != nil {
		return nil, err
	}
	cm, err := cs.CoreV1().ConfigMaps(namespace).Get(context.Background(), name, metav1.GetOptions{})
	if err != nil {
		return nil, fmt.Errorf("获取 ConfigMap %s 失败: %w", name, err)
	}
	binary := make([]string, 0, len(cm.BinaryData))
	for k := range cm.BinaryData {
		binary = append(binary, k)
	}
	sort.Strings(binary)
	return &ConfigMapDetail{
		Name: cm.Name, Namespace: cm.Namespace, Data: cm.Data, Binary: binary,
		Age: formatAge(time.Since(cm.CreationTimestamp.Time)),
	}, nil
}

// ListSecrets Secret 列表（只给键名）
func (s *K8SService) ListSecrets(clusterID uint, namespace string) ([]SecretItem, error) {
	cs, err := s.clientset(clusterID)
	if err != nil {
		return nil, err
	}
	list, err := cs.CoreV1().Secrets(namespace).List(context.Background(), metav1.ListOptions{})
	if err != nil {
		return nil, fmt.Errorf("获取 Secret 失败: %w", err)
	}
	now := time.Now()
	out := make([]SecretItem, 0, len(list.Items))
	for i := range list.Items {
		sec := &list.Items[i]
		// 跳过 K8s 自动生成的 SA token，列表里一堆 noise
		if sec.Type == corev1.SecretTypeServiceAccountToken {
			continue
		}
		keys := make([]string, 0, len(sec.Data))
		for k := range sec.Data {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		out = append(out, SecretItem{
			Name: sec.Name, Namespace: sec.Namespace, Type: string(sec.Type), Keys: keys,
			Age: formatAge(now.Sub(sec.CreationTimestamp.Time)),
		})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

// GetSecret Secret 详情：只给键名 + 值长度，**不返回内容**
func (s *K8SService) GetSecret(clusterID uint, namespace, name string) (*SecretDetail, error) {
	cs, err := s.clientset(clusterID)
	if err != nil {
		return nil, err
	}
	sec, err := cs.CoreV1().Secrets(namespace).Get(context.Background(), name, metav1.GetOptions{})
	if err != nil {
		return nil, fmt.Errorf("获取 Secret %s 失败: %w", name, err)
	}
	keys := make([]string, 0, len(sec.Data))
	sizes := map[string]int{}
	for k, v := range sec.Data {
		keys = append(keys, k)
		sizes[k] = len(v)
	}
	sort.Strings(keys)
	return &SecretDetail{
		Name: sec.Name, Namespace: sec.Namespace, Type: string(sec.Type),
		Keys: keys, KeyBytes: sizes, Age: formatAge(time.Since(sec.CreationTimestamp.Time)),
	}, nil
}

// ListPVCs 存储卷声明列表
func (s *K8SService) ListPVCs(clusterID uint, namespace, status string) ([]PVCItem, error) {
	cs, err := s.clientset(clusterID)
	if err != nil {
		return nil, err
	}
	list, err := cs.CoreV1().PersistentVolumeClaims(namespace).List(context.Background(), metav1.ListOptions{})
	if err != nil {
		return nil, fmt.Errorf("获取 PVC 失败: %w", err)
	}
	now := time.Now()
	out := make([]PVCItem, 0, len(list.Items))
	for i := range list.Items {
		p := &list.Items[i]
		modes := make([]string, 0, len(p.Spec.AccessModes))
		for _, m := range p.Spec.AccessModes {
			modes = append(modes, string(m))
		}
		capacity := ""
		if q, ok := p.Status.Capacity[corev1.ResourceStorage]; ok {
			capacity = q.String()
		}
		sc := ""
		if p.Spec.StorageClassName != nil {
			sc = *p.Spec.StorageClassName
		}
		out = append(out, PVCItem{
			Name: p.Name, Namespace: p.Namespace, Status: string(p.Status.Phase),
			Capacity: capacity, StorageClass: sc, AccessModes: modes, VolumeName: p.Spec.VolumeName,
			Age: formatAge(now.Sub(p.CreationTimestamp.Time)),
		})
	}
	// 按状态过滤：问「哪些 PVC 没绑上」直接用 status=Pending（含 Lost），
	// 不用把全部 PVC 拉下来自己筛。
	if status != "" {
		keep := make([]PVCItem, 0, len(out))
		for _, it := range out {
			if status == "unbound" {
				if it.Status == "Pending" || it.Status == "Lost" {
					keep = append(keep, it)
				}
				continue
			}
			if it.Status == status {
				keep = append(keep, it)
			}
		}
		out = keep
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}
