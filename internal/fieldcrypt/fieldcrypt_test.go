package fieldcrypt

import (
	"os"
	"strings"
	"testing"
)

func withKey(t *testing.T, key string) {
	t.Helper()
	old1, had1 := os.LookupEnv("ZEBRA_FIELD_KEY")
	old2, had2 := os.LookupEnv("ZEBRA_SECRET_KEY")
	t.Cleanup(func() {
		if had1 {
			os.Setenv("ZEBRA_FIELD_KEY", old1)
		} else {
			os.Unsetenv("ZEBRA_FIELD_KEY")
		}
		if had2 {
			os.Setenv("ZEBRA_SECRET_KEY", old2)
		} else {
			os.Unsetenv("ZEBRA_SECRET_KEY")
		}
	})
	os.Setenv("ZEBRA_FIELD_KEY", key)
	os.Unsetenv("ZEBRA_SECRET_KEY")
	if err := Init(); err != nil {
		t.Fatalf("Init: %v", err)
	}
}

const testKey = "000102030405060708090a0b0c0d0e0f101112131415161718191a1b1c1d1e1f"

func TestRoundTrip(t *testing.T) {
	withKey(t, testKey)
	plain := "k8s-bearer-token-abc123"
	ct := Encrypt(plain)
	if ct == plain || !IsEncrypted(ct) {
		t.Fatalf("没有加密：%q", ct)
	}
	if got := Decrypt(ct); got != plain {
		t.Fatalf("解密不一致：%q != %q", got, plain)
	}
}

func TestEncryptTwiceGivesDifferentCiphertext(t *testing.T) {
	withKey(t, testKey)
	a := Encrypt("same-value")
	b := Encrypt("same-value")
	if a == b {
		t.Fatal("两次加密结果相同 → nonce 没有随机化")
	}
	if Decrypt(a) != Decrypt(b) {
		t.Fatal("两次解密结果不一致")
	}
}

func TestEmptyAndIdempotent(t *testing.T) {
	withKey(t, testKey)
	if Encrypt("") != "" {
		t.Fatal("空串不应加密")
	}
	ct := Encrypt("x")
	if Encrypt(ct) != ct {
		t.Fatal("已加密的内容不应二次加密")
	}
}

func TestPlaintextBackwardCompatible(t *testing.T) {
	// 迁移前的老数据是明文：解密必须原样返回，否则上线瞬间所有集群都连不上
	withKey(t, testKey)
	if got := Decrypt("legacy-plaintext-token"); got != "legacy-plaintext-token" {
		t.Fatalf("历史明文应原样返回，got %q", got)
	}
}

func TestDisabledWithoutKey(t *testing.T) {
	old1, _ := os.LookupEnv("ZEBRA_FIELD_KEY")
	old2, _ := os.LookupEnv("ZEBRA_SECRET_KEY")
	t.Cleanup(func() {
		if old1 != "" {
			os.Setenv("ZEBRA_FIELD_KEY", old1)
		}
		if old2 != "" {
			os.Setenv("ZEBRA_SECRET_KEY", old2)
		}
	})
	os.Unsetenv("ZEBRA_FIELD_KEY")
	os.Unsetenv("ZEBRA_SECRET_KEY")
	if err := Init(); err == nil {
		t.Fatal("没有 key 时应返回错误（用于启动告警）")
	}
	if Enabled() {
		t.Fatal("没有 key 时不应判定为加密模式")
	}
	if Encrypt("abc") != "abc" {
		t.Fatal("明文模式应原样返回")
	}
}

func TestDeriveFromSecretKey(t *testing.T) {
	os.Unsetenv("ZEBRA_FIELD_KEY")
	os.Setenv("ZEBRA_SECRET_KEY", "settings-secret")
	t.Cleanup(func() { os.Unsetenv("ZEBRA_SECRET_KEY") })
	if err := Init(); err != nil {
		t.Fatalf("应从 ZEBRA_SECRET_KEY 派生 key：%v", err)
	}
	ct := Encrypt("v")
	if !strings.HasPrefix(ct, "enc:v1:") {
		t.Fatalf("密文前缀不对：%q", ct)
	}
	if Decrypt(ct) != "v" {
		t.Fatal("派生 key 加解密不一致")
	}
}
