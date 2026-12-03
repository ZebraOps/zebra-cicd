package core

import (
	"encoding/base64"
	"net"
	"path/filepath"
	"strings"
	"time"

	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/tools/clientcmd"
	"k8s.io/client-go/util/homedir"
)

type K8sClient struct {
	config *rest.Config
}

// normalizeCertData 兼容两种输入：
//  1. kubeconfig 里导出的 base64（"LS0tLS1CRUdJTi..."）
//  2. 已经解码过的 PEM 文本（"-----BEGIN CERTIFICATE-----"）
// ZebraCICD 的落库字段是文本，前端/接口拿到的多半是 base64，直接塞进 CertData 会报
// "tls: failed to find any PEM data in certificate input"。
func normalizeCertData(v string) []byte {
	trimmed := strings.TrimSpace(v)
	if trimmed == "" {
		return nil
	}
	if strings.Contains(trimmed, "-----BEGIN") {
		return []byte(trimmed)
	}
	if decoded, err := base64.StdEncoding.DecodeString(trimmed); err == nil && strings.Contains(string(decoded), "-----BEGIN") {
		return decoded
	}
	return []byte(trimmed)
}

// NewRestConfigFromClusterConfig 构造 rest.Config。
// 抽出来是为了让 typed client（kubernetes.Clientset）和 dynamic client 共用同一套认证，
// 后者要用来 apply 这类没有 typed API 的资源（StatefulSet/CronJob/Ingress...）。
func NewRestConfigFromClusterConfig(apiServer, caCert, clientCert, clientKey, token string, skipVerify bool) (*rest.Config, error) {
	var config *rest.Config

	if token != "" {
		// 使用Token认证
		config = &rest.Config{
			Host: apiServer,
			TLSClientConfig: rest.TLSClientConfig{
				CAData:   normalizeCertData(caCert),
				CertData: normalizeCertData(clientCert),
				KeyData:  normalizeCertData(clientKey),
			},
			BearerToken: token,
		}
	} else {
		// 使用证书认证
		config = &rest.Config{
			Host: apiServer,
			TLSClientConfig: rest.TLSClientConfig{
				CAData:   normalizeCertData(caCert),
				CertData: normalizeCertData(clientCert),
				KeyData:  normalizeCertData(clientKey),
			},
		}
	}

	// 根据SkipVerify字段决定是否跳过证书验证。
	// 注意：client-go 不允许 Insecure=true 与 CAData 同时存在（会报
	// "specifying a root certificates file with the insecure flag is not allowed"），
	// 所以跳过验证时必须把 CAData 清掉。
	if skipVerify {
		config.TLSClientConfig.Insecure = true
		config.TLSClientConfig.CAData = nil
		config.TLSClientConfig.CAFile = ""
	}

	// 只给「建连」设上限（5s），不给整个请求设 Deadline：
	// 黑洞的 api_server（地址写错、VPC 不通）会让 TCP 握手挂到操作系统默认的 20s+，
	// 首页探一次集群就把整页读数拖住；而日志流 / watch 是长连接，
	// 给 config.Timeout 会把它们中途掐断。dialer 只作用于握手，两者都照顾到。
	if config.Dial == nil {
		config.Dial = (&net.Dialer{
			Timeout:   5 * time.Second,
			KeepAlive: 30 * time.Second,
		}).DialContext
	}

	return config, nil
}

// NewK8sClientFromClusterConfig 根据集群配置创建K8s客户端
func NewK8sClientFromClusterConfig(apiServer, caCert, clientCert, clientKey, token string, skipVerify bool) (*kubernetes.Clientset, error) {
	config, err := NewRestConfigFromClusterConfig(apiServer, caCert, clientCert, clientKey, token, skipVerify)
	if err != nil {
		return nil, err
	}
	return kubernetes.NewForConfig(config)
}

// NewDynamicClientFromClusterConfig 动态客户端：按 GVR apply 任意资源
func NewDynamicClientFromClusterConfig(apiServer, caCert, clientCert, clientKey, token string, skipVerify bool) (dynamic.Interface, error) {
	config, err := NewRestConfigFromClusterConfig(apiServer, caCert, clientCert, clientKey, token, skipVerify)
	if err != nil {
		return nil, err
	}
	return dynamic.NewForConfig(config)
}

// NewK8sClientFromKubeConfig 从kubeconfig文件创建K8s客户端
func NewK8sClientFromKubeConfig(kubeconfigPath string) (*kubernetes.Clientset, error) {
	if kubeconfigPath == "" {
		// 尝试使用默认路径
		homeDir := homedir.HomeDir()
		if homeDir != "" {
			kubeconfigPath = filepath.Join(homeDir, ".kube", "config")
		}
	}

	// 构建配置加载规则
	loadingRules := clientcmd.NewDefaultClientConfigLoadingRules()
	loadingRules.ExplicitPath = kubeconfigPath

	// 获取客户端配置
	configOverrides := &clientcmd.ConfigOverrides{}
	clientConfig := clientcmd.NewNonInteractiveDeferredLoadingClientConfig(
		loadingRules,
		configOverrides,
	)

	// 获取REST配置
	config, err := clientConfig.ClientConfig()
	if err != nil {
		return nil, err
	}

	return kubernetes.NewForConfig(config)
}
