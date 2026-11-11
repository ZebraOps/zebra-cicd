package service

import (
	"encoding/base64"
	"fmt"
	"strings"

	"k8s.io/client-go/tools/clientcmd"
)

// KubeconfigImport 从 kubeconfig 解析出来的集群接入信息
type KubeconfigImport struct {
	Name       string   `json:"name"` // 建议的集群名（取 context 名）
	APIServer  string   `json:"api_server"`
	CACert     string   `json:"ca_cert"`     // PEM 文本（与手工填写格式一致）
	ClientCert string   `json:"client_cert"` // PEM 文本
	ClientKey  string   `json:"client_key"`
	Token      string   `json:"token"`
	Namespace  string   `json:"namespace"`
	Context    string   `json:"context"`
	SkipVerify bool     `json:"skip_verify"`
	Warnings   []string `json:"warnings"`
}

// ParseKubeconfig 把用户粘贴的 kubeconfig 转成本系统需要的字段。
//
// 支持两种凭据：client 证书（certificate-authority-data / client-certificate-data /
// client-key-data）和 Bearer token。它们都是 kubeconfig 里内嵌的数据。
//
// 明确不支持的（会给出可操作的提示，而不是让用户填完之后发现连不上）：
//   - exec 插件（aws/gke/oidc 等动态取 token）——需要本机装对应插件
//   - auth-provider（老的 gcp/oidc 写法）
//   - 只写了文件路径而没写 data 的证书（我们的服务读不到用户机器上的文件）
func (s *K8SService) ParseKubeconfig(content string) (*KubeconfigImport, error) {
	content = strings.TrimSpace(content)
	if content == "" {
		return nil, fmt.Errorf("kubeconfig 内容为空")
	}
	cfg, err := clientcmd.Load([]byte(content))
	if err != nil {
		return nil, fmt.Errorf("解析 kubeconfig 失败：%v", err)
	}

	ctxName := cfg.CurrentContext
	if ctxName == "" {
		return nil, fmt.Errorf("kubeconfig 里没有 current-context，无法确定用哪个集群")
	}
	kctx, ok := cfg.Contexts[ctxName]
	if !ok {
		return nil, fmt.Errorf("kubeconfig 里找不到 context %q", ctxName)
	}
	cluster, ok := cfg.Clusters[kctx.Cluster]
	if !ok {
		return nil, fmt.Errorf("context %q 指向的集群 %q 不存在", ctxName, kctx.Cluster)
	}
	if cluster.Server == "" {
		return nil, fmt.Errorf("集群 %q 没有 server 地址", kctx.Cluster)
	}

	out := &KubeconfigImport{
		Name:      ctxName,
		Context:   ctxName,
		APIServer: cluster.Server,
		Namespace: kctx.Namespace,
		Warnings:  []string{},
	}
	if out.Namespace == "" {
		out.Namespace = "default"
	}

	// CA
	if len(cluster.CertificateAuthorityData) > 0 {
		out.CACert = string(cluster.CertificateAuthorityData)
	} else if cluster.CertificateAuthority != "" {
		out.Warnings = append(out.Warnings,
			fmt.Sprintf("kubeconfig 里 CA 是文件路径（%s），服务端读不到；请改成内嵌的 certificate-authority-data，或勾选「跳过证书校验」", cluster.CertificateAuthority))
	}
	if cluster.InsecureSkipTLSVerify {
		out.SkipVerify = true
	}

	// 用户凭据
	auth := cfg.AuthInfos[kctx.AuthInfo]
	if auth != nil {
		if len(auth.ClientCertificateData) > 0 {
			out.ClientCert = string(auth.ClientCertificateData)
		} else if auth.ClientCertificate != "" {
			out.Warnings = append(out.Warnings, "客户端证书是文件路径，请改用内嵌的 client-certificate-data")
		}
		if len(auth.ClientKeyData) > 0 {
			out.ClientKey = string(auth.ClientKeyData)
		} else if auth.ClientKey != "" {
			out.Warnings = append(out.Warnings, "客户端私钥是文件路径，请改用内嵌的 client-key-data")
		}
		if auth.Token != "" {
			out.Token = auth.Token
		} else if auth.TokenFile != "" {
			out.Warnings = append(out.Warnings, "token 存在文件里（tokenFile），服务端读不到；请把 token 直接写进 kubeconfig")
		}
		if auth.Exec != nil {
			out.Warnings = append(out.Warnings,
				fmt.Sprintf("这个 kubeconfig 用 exec 插件取凭据（%s），本系统无法执行本地插件；请改用 serviceaccount token 或客户端证书", auth.Exec.Command))
		}
		if auth.AuthProvider != nil {
			out.Warnings = append(out.Warnings,
				fmt.Sprintf("这个 kubeconfig 用 auth-provider %q（已废弃），本系统不支持；请改用 token 或客户端证书", auth.AuthProvider.Name))
		}
	}

	if out.Token == "" && out.ClientCert == "" {
		out.Warnings = append(out.Warnings, "没有找到可用的凭据（token 或客户端证书），导入后连不上集群")
	}
	if out.Token != "" && out.ClientCert != "" {
		out.Warnings = append(out.Warnings, "同时存在 token 与客户端证书，本系统只用其中一种（token 优先）")
	}

	// kubeconfig 里 data 字段是 base64；上面取到的是 clientcmd 已解码的字节，转成 PEM 文本存库
	if out.CACert != "" && !strings.Contains(out.CACert, "BEGIN") {
		out.CACert = decodeMaybeBase64(out.CACert)
	}
	if out.ClientCert != "" && !strings.Contains(out.ClientCert, "BEGIN") {
		out.ClientCert = decodeMaybeBase64(out.ClientCert)
	}
	if out.ClientKey != "" && !strings.Contains(out.ClientKey, "BEGIN") {
		out.ClientKey = decodeMaybeBase64(out.ClientKey)
	}
	return out, nil
}

func decodeMaybeBase64(v string) string {
	if b, err := base64.StdEncoding.DecodeString(v); err == nil && len(b) > 0 {
		return string(b)
	}
	return v
}
