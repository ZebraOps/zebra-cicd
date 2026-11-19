package service

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"gorm.io/gorm"
)

// ConfigMap / Secret 的版本快照与回滚。
//
// 为什么平台自己存：k8s 的 ConfigMap/Secret **没有历史版本**，改错了只能靠
// 「记得原来是什么」。而这两个对象恰恰是最常被临时改的（调参数、换口令），
// 出事时又最需要「刚才那一版」。
//
// 存什么：**完整内容**。ConfigMap 存 data+binaryData 明文，Secret 存 base64 原样
// （不额外加密：它已经是 base64 的 k8s 对象，平台的凭据加密是另一层，不能混）；
// 快照只在平台 DB 里，随备份走，不进 Git、不进日志。

// K8SObjectVersion 一条版本快照
type K8SObjectVersion struct {
	ID        uint      `gorm:"primaryKey" json:"id"`
	ClusterID uint      `gorm:"index" json:"cluster_id"`
	Kind      string    `gorm:"size:16;index" json:"kind"` // configmap / secret
	Namespace string    `gorm:"size:128" json:"namespace"`
	Name      string    `gorm:"size:253;index" json:"name"`
	Data      string    `gorm:"type:text" json:"-"`        // JSON: {"data":{...},"binary":{...}}
	Keys      string    `gorm:"type:text" json:"keys"`     // 逗号分隔的键名，列表页展示用
	Operator  string    `gorm:"size:64" json:"operator"`   // 谁改的
	Action    string    `gorm:"size:16" json:"action"`     // update / rollback / restore-point
	Note      string    `gorm:"size:255" json:"note"`
	CreatedAt time.Time `json:"created_at"`
}

func (K8SObjectVersion) TableName() string { return "k8s_object_versions" }

// KeepObjectVersions 每个对象保留多少份历史。
//
// 不清理的后果是确定的：一个 ConfigMap 一天改 10 次，一年就是 3650 份完整内容
// （data 是 text，几 KB 到几十 KB），表会先撑爆磁盘再拖慢列表查询。
// 20 份够覆盖「改错了想回两步」的真实场景；更久的靠数据库备份。
const KeepObjectVersions = 20

// Snapshot 记录一份版本快照（失败不阻断主流程：宁可少一条历史，也不要在改配置时直接失败）
func (s *K8SService) Snapshot(clusterID uint, kind, namespace, name, operator, action string,
	data map[string]string, binary map[string][]byte) {
	if s.db == nil {
		return
	}
	payload := map[string]any{"data": data}
	if len(binary) > 0 {
		b64 := map[string]string{}
		for k, v := range binary {
			b64[k] = base64.StdEncoding.EncodeToString(v)
		}
		payload["binary"] = b64
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return
	}
	keys := make([]string, 0, len(data)+len(binary))
	for k := range data {
		keys = append(keys, k)
	}
	for k := range binary {
		keys = append(keys, k)
	}
	v := K8SObjectVersion{
		ClusterID: clusterID, Kind: kind, Namespace: namespace, Name: name,
		Data: string(raw), Keys: joinKeys(keys), Operator: operator, Action: action,
	}
	if err := s.db.Create(&v).Error; err == nil {
		s.pruneObjectVersions(clusterID, kind, namespace, name)
	}
}

// pruneObjectVersions 只留最近 KeepObjectVersions 份。
// 删的是最老的，保留最近的 —— 目录里立刻能看到的，永远是最近改的几版。
func (s *K8SService) pruneObjectVersions(clusterID uint, kind, namespace, name string) {
	var ids []uint
	err := s.db.Model(&K8SObjectVersion{}).
		Where("cluster_id = ? AND kind = ? AND namespace = ? AND name = ?",
			clusterID, kind, namespace, name).
		Order("id DESC").Offset(KeepObjectVersions).Pluck("id", &ids).Error
	if err != nil || len(ids) == 0 {
		return
	}
	_ = s.db.Where("id IN ?", ids).Delete(&K8SObjectVersion{}).Error
}

func joinKeys(keys []string) string {
	out := ""
	for i, k := range keys {
		if i > 0 {
			out += ","
		}
		out += k
	}
	return out
}

// ListObjectVersions 列出版本（不返回内容，只看谁在什么时候改了什么键）
func (s *K8SService) ListObjectVersions(clusterID uint, kind, namespace, name string, limit int) ([]K8SObjectVersion, error) {
	if s.db == nil {
		return nil, fmt.Errorf("平台数据库不可用，无法读取版本历史")
	}
	if limit <= 0 || limit > 100 {
		limit = 20
	}
	var rows []K8SObjectVersion
	err := s.db.Where("cluster_id = ? AND kind = ? AND namespace = ? AND name = ?",
		clusterID, kind, namespace, name).
		Order("id DESC").Limit(limit).Find(&rows).Error
	return rows, err
}

// RestoreObjectVersion 回滚到指定版本。
//
// 先给「当前内容」拍一张快照再回滚：否则回滚本身会覆盖掉唯一的内容，
// 滚错了就再也回不来（这是回滚功能最容易犯的错）。
func (s *K8SService) RestoreObjectVersion(clusterID uint, versionID uint, operator string) (*ConfigChange, error) {
	if s.db == nil {
		return nil, fmt.Errorf("平台数据库不可用，无法回滚")
	}
	var v K8SObjectVersion
	if err := s.db.First(&v, versionID).Error; err != nil {
		return nil, fmt.Errorf("版本 %d 不存在: %w", versionID, err)
	}
	var payload struct {
		Data   map[string]string `json:"data"`
		Binary map[string]string `json:"binary"`
	}
	if err := json.Unmarshal([]byte(v.Data), &payload); err != nil {
		return nil, fmt.Errorf("版本内容解析失败: %w", err)
	}

	cs, err := s.clientset(clusterID)
	if err != nil {
		return nil, err
	}

	switch v.Kind {
	case "configmap":
		cur, err := cs.CoreV1().ConfigMaps(v.Namespace).Get(context.Background(), v.Name, metav1.GetOptions{})
		if err != nil {
			return nil, fmt.Errorf("读取 ConfigMap 失败: %w", err)
		}
		s.Snapshot(clusterID, "configmap", v.Namespace, v.Name, operator, "restore-point",
			cur.Data, cur.BinaryData)

		cm, err := cs.CoreV1().ConfigMaps(v.Namespace).Get(context.Background(), v.Name, metav1.GetOptions{})
		if err != nil {
			return nil, fmt.Errorf("读取 ConfigMap 失败: %w", err)
		}
		cm.Data = payload.Data
		cm.BinaryData = nil
		if len(payload.Binary) > 0 {
			cm.BinaryData = map[string][]byte{}
			for k, b64 := range payload.Binary {
				raw, err := base64.StdEncoding.DecodeString(b64)
				if err != nil {
					return nil, fmt.Errorf("版本里的二进制键 %s 解码失败: %w", k, err)
				}
				cm.BinaryData[k] = raw
			}
		}
		if _, err := cs.CoreV1().ConfigMaps(v.Namespace).Update(context.Background(), cm, metav1.UpdateOptions{}); err != nil {
			return nil, fmt.Errorf("回滚 ConfigMap 失败: %w", err)
		}
		return &ConfigChange{DryRun: false, Applied: true, Message: "已回滚到版本 " + fmt.Sprint(v.ID)}, nil

	case "secret":
		cur, err := cs.CoreV1().Secrets(v.Namespace).Get(context.Background(), v.Name, metav1.GetOptions{})
		if err != nil {
			return nil, fmt.Errorf("读取 Secret 失败: %w", err)
		}
		s.Snapshot(clusterID, "secret", v.Namespace, v.Name, operator, "restore-point", nil, cur.Data)

		sec, err := cs.CoreV1().Secrets(v.Namespace).Get(context.Background(), v.Name, metav1.GetOptions{})
		if err != nil {
			return nil, fmt.Errorf("读取 Secret 失败: %w", err)
		}
		newData := map[string][]byte{}
		for k, val := range payload.Data {
			newData[k] = []byte(val)
		}
		for k, b64 := range payload.Binary {
			raw, err := base64.StdEncoding.DecodeString(b64)
			if err != nil {
				return nil, fmt.Errorf("版本里的键 %s 解码失败: %w", k, err)
			}
			newData[k] = raw
		}
		sec.Data = newData
		if _, err := cs.CoreV1().Secrets(v.Namespace).Update(context.Background(), sec, metav1.UpdateOptions{}); err != nil {
			return nil, fmt.Errorf("回滚 Secret 失败: %w", err)
		}
		return &ConfigChange{DryRun: false, Applied: true, Message: "已回滚到版本 " + fmt.Sprint(v.ID)}, nil
	}
	return nil, fmt.Errorf("不支持的资源类型 %s", v.Kind)
}

var _ = gorm.ErrRecordNotFound
