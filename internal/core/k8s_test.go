package core

import (
	"context"
	"encoding/base64"
	"encoding/pem"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

func TestNormalizeCertData(t *testing.T) {
	pemText := "-----BEGIN CERTIFICATE-----\nMIIB\n-----END CERTIFICATE-----\n"
	b64 := base64.StdEncoding.EncodeToString([]byte(pemText))

	// 纯文本分支返回的是 TrimSpace 后的内容；base64 分支返回的是解码原文（保留内部换行）。
	trimmedPEM := strings.TrimSpace(pemText)

	cases := []struct {
		name string
		in   string
		want string // 空字符串表示 nil
	}{
		{"空输入", "", ""},
		{"纯空白", "   \n	 ", ""},
		{"已是 PEM", pemText, trimmedPEM},
		{"PEM 前后有空白", "  " + pemText + "  \n", trimmedPEM},
		{"base64 编码的 PEM", b64, pemText},
		{"base64 有换行/空白", " " + b64 + "\n", pemText},
		{"既不是 PEM 也不是合法 base64", "not-base64!!!", "not-base64!!!"},
		{"合法 base64 但不是证书", base64.StdEncoding.EncodeToString([]byte("hello")), base64.StdEncoding.EncodeToString([]byte("hello"))},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := normalizeCertData(tc.in)
			if tc.want == "" {
				if got != nil {
					t.Fatalf("normalizeCertData(%q) = %q, want nil", tc.in, string(got))
				}
				return
			}
			if string(got) != tc.want {
				t.Fatalf("normalizeCertData(%q) = %q, want %q", tc.in, string(got), tc.want)
			}
		})
	}
}

// newTLSClusterServer 返回一个 TLS 假 apiserver 和它的证书 PEM（未 base64）。
func newTLSClusterServer(t *testing.T) (*httptest.Server, string) {
	t.Helper()
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/namespaces" {
			t.Errorf("未预期的请求路径: %s", r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"kind":"NamespaceList","apiVersion":"v1","metadata":{},`+
			`"items":[{"metadata":{"name":"default"}},{"metadata":{"name":"prod"}}]}`)
	}))
	t.Cleanup(srv.Close)
	block := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: srv.Certificate().Raw})
	return srv, string(block)
}

func TestNewK8sClientFromClusterConfig_TLS(t *testing.T) {
	t.Run("token + skipVerify + 同时给了 CA 也能连通", func(t *testing.T) {
		srv, caPEM := newTLSClusterServer(t)
		// 这里故意同时传 CA 和 skipVerify=true：client-go 不允许 Insecure 与 CAData 共存，
		// 实现必须清掉 CAData，否则构造/请求会报 "specifying a root certificates file with the insecure flag is not allowed"。
		cs, err := NewK8sClientFromClusterConfig(srv.URL, caPEM, "", "", "token-abc", true)
		if err != nil {
			t.Fatalf("构造 client 失败: %v", err)
		}
		list, err := cs.CoreV1().Namespaces().List(context.Background(), metav1.ListOptions{})
		if err != nil {
			t.Fatalf("请求失败: %v", err)
		}
		if len(list.Items) != 2 || list.Items[1].Name != "prod" {
			t.Fatalf("namespaces = %+v", list.Items)
		}
	})

	t.Run("base64 的 CA 能正确解码并校验通过", func(t *testing.T) {
		srv, caPEM := newTLSClusterServer(t)
		b64 := base64.StdEncoding.EncodeToString([]byte(caPEM))
		cs, err := NewK8sClientFromClusterConfig(srv.URL, b64, "", "", "token-abc", false)
		if err != nil {
			t.Fatalf("构造 client 失败: %v", err)
		}
		if _, err := cs.CoreV1().Namespaces().List(context.Background(), metav1.ListOptions{}); err != nil {
			t.Fatalf("base64 CA 未生效，请求失败: %v", err)
		}
	})

	t.Run("不跳过校验且无 CA 时证书校验失败", func(t *testing.T) {
		srv, _ := newTLSClusterServer(t)
		cs, err := NewK8sClientFromClusterConfig(srv.URL, "", "", "", "token-abc", false)
		if err != nil {
			t.Fatalf("构造 client 失败: %v", err)
		}
		_, err = cs.CoreV1().Namespaces().List(context.Background(), metav1.ListOptions{})
		if err == nil {
			t.Fatal("期望证书校验失败，实际成功")
		}
		if !strings.Contains(err.Error(), "certificate") {
			t.Fatalf("错误 = %q, 期望包含 certificate", err.Error())
		}
	})
}

func TestNewK8sClientFromClusterConfig_EmptyAPIServer(t *testing.T) {
	cs, err := NewK8sClientFromClusterConfig("", "", "", "", "token", true)
	if err != nil {
		// 部分 client-go 版本在构造阶段就会拒绝空 Host，也属可接受行为
		if !strings.Contains(strings.ToLower(err.Error()), "host") {
			t.Fatalf("构造错误 = %q, 期望与 host 相关", err.Error())
		}
		return
	}
	_, err = cs.CoreV1().Namespaces().List(context.Background(), metav1.ListOptions{})
	if err == nil {
		t.Fatal("空 apiServer 应该报错，实际成功")
	}
	if !strings.Contains(strings.ToLower(err.Error()), "host") {
		t.Fatalf("错误 = %q, 期望与 host 相关", err.Error())
	}
}

func TestNewK8sClientFromKubeConfig_MissingFile(t *testing.T) {
	// 不用 t.TempDir()：本机 TEMP 目录在测试进程里不可用，直接用仓库内不存在的相对路径。
	missing := filepath.Join("testdata", "no-such-kubeconfig.yaml")
	_, err := NewK8sClientFromKubeConfig(missing)
	if err == nil {
		t.Fatal("期望 kubeconfig 不存在的错误，实际为 nil")
	}
	if !strings.Contains(err.Error(), "no-such-kubeconfig.yaml") {
		t.Fatalf("错误 = %q, 期望包含文件名", err.Error())
	}
}

func TestNewK8sClientFromKubeConfig_InvalidContent(t *testing.T) {
	// 用仓库根目录必存在的 go.mod 当作 kubeconfig：内容不是合法 kubeconfig，覆盖"文件存在但内容非法"的错误映射。
	path := filepath.Join("..", "..", "go.mod")
	_, err := NewK8sClientFromKubeConfig(path)
	if err == nil {
		t.Fatal("期望 kubeconfig 内容非法的错误，实际为 nil")
	}
	if !strings.Contains(err.Error(), "go.mod") {
		t.Fatalf("错误 = %q, 期望包含文件名 go.mod", err.Error())
	}
	if !strings.Contains(strings.ToLower(err.Error()), "config") {
		t.Fatalf("错误 = %q, 期望包含 config 相关描述", err.Error())
	}
}
