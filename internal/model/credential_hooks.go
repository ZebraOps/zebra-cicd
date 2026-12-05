package model

import (
	"github.com/ZebraOps/zebra-cicd/internal/fieldcrypt"
	"gorm.io/gorm"
)

// 凭据字段的加解密钩子。
//
// 为什么挂在模型层而不是每个 service 里手动加解密：
// 这些字段被很多路径读写（创建、更新、部署取用、健康检查、Git 同步、镜像校验），
// 只要漏一处就会出现「写进去是密文、读出来当明文用」——表现为 K8s 401 / Git 认证失败，
// 而错误信息完全看不出是加密的问题。挂模型只有一个入口。
//
// 注意：GORM 的 map 形式更新（Updates(map[string]any{...})）**不会触发模型钩子**。
// 因此凭据字段只允许用结构体形式写入；CICD 里的凭据写入路径都已确认是结构体
// （Create / Save / Updates(&struct)），见 verify 脚本。

// ---- K8s 集群 ----
func (m *K8SCluster) BeforeSave(_ *gorm.DB) error {
	m.Token = fieldcrypt.Encrypt(m.Token)
	m.CaCert = fieldcrypt.Encrypt(m.CaCert)
	m.ClientCert = fieldcrypt.Encrypt(m.ClientCert)
	m.ClientKey = fieldcrypt.Encrypt(m.ClientKey)
	return nil
}

func (m *K8SCluster) AfterFind(_ *gorm.DB) error {
	m.Token = fieldcrypt.Decrypt(m.Token)
	m.CaCert = fieldcrypt.Decrypt(m.CaCert)
	m.ClientCert = fieldcrypt.Decrypt(m.ClientCert)
	m.ClientKey = fieldcrypt.Decrypt(m.ClientKey)
	return nil
}

// ---- Git 服务器 ----
func (m *GitServer) BeforeSave(_ *gorm.DB) error {
	m.Token = fieldcrypt.Encrypt(m.Token)
	return nil
}

func (m *GitServer) AfterFind(_ *gorm.DB) error {
	m.Token = fieldcrypt.Decrypt(m.Token)
	return nil
}

// ---- 镜像仓库 ----
func (m *ImageRepository) BeforeSave(_ *gorm.DB) error {
	m.Password = fieldcrypt.Encrypt(m.Password)
	return nil
}

func (m *ImageRepository) AfterFind(_ *gorm.DB) error {
	m.Password = fieldcrypt.Decrypt(m.Password)
	return nil
}

// ---- Linux 节点 ----
func (m *Server) BeforeSave(_ *gorm.DB) error {
	m.Password = fieldcrypt.Encrypt(m.Password)
	m.PrivateKey = fieldcrypt.Encrypt(m.PrivateKey)
	return nil
}

func (m *Server) AfterFind(_ *gorm.DB) error {
	m.Password = fieldcrypt.Decrypt(m.Password)
	m.PrivateKey = fieldcrypt.Decrypt(m.PrivateKey)
	return nil
}

// ---- 云服务商 ----
func (m *CloudProvider) BeforeSave(_ *gorm.DB) error {
	m.SecretKey = fieldcrypt.Encrypt(m.SecretKey)
	return nil
}

func (m *CloudProvider) AfterFind(_ *gorm.DB) error {
	m.SecretKey = fieldcrypt.Decrypt(m.SecretKey)
	return nil
}
