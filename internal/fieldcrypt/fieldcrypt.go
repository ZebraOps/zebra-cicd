// Package fieldcrypt 做「字段级加密」：把凭据类字段在写库前加密、读库后解密。
//
// 为什么需要：K8s token / Git token / SSH 私钥 / 镜像仓库口令原来都是明文存在 PG 里。
// 库文件、pg_dump 备份、只读账号随便哪条泄漏，等于把这些凭据一起交出去。
// 平台的「接口不返回口令」只挡住了应用层，挡不住拿到数据库的人。
//
// 设计要点：
//  1. **AES-256-GCM**，每条记录独立随机 nonce，密文带 `enc:v1:` 前缀。
//     前缀是版本标记：以后换算法/换 key，可以按前缀分流出解密路径。
//  2. **兼容历史明文**：解密时没有前缀就原样返回，所以可以先上线代码、再跑迁移，
//     不会出现「上线瞬间所有集群都连不上」。
//  3. **key 只从环境变量来**：`ZEBRA_FIELD_KEY`（32 字节 hex/base64）；
//     没配时从 `ZEBRA_SECRET_KEY` 派生（sha256）。两者都没有 → 明文模式并打印警告，
//     宁可显式降级也不要在启动时直接崩掉本地环境。
//  4. **空字符串不加密**：空值保持空，避免「没配 token」变成「配了一个能解出空串的密文」。
package fieldcrypt

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
)

const prefix = "enc:v1:"

var (
	aead    cipher.AEAD
	enabled bool
	warnErr error
)

// Init 在启动时调用一次
func Init() error {
	key, err := resolveKey()
	if err != nil {
		enabled = false
		warnErr = err
		return err
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		enabled = false
		warnErr = err
		return err
	}
	g, err := cipher.NewGCM(block)
	if err != nil {
		enabled = false
		warnErr = err
		return err
	}
	aead = g
	enabled = true
	return nil
}

func resolveKey() ([]byte, error) {
	if raw := strings.TrimSpace(os.Getenv("ZEBRA_FIELD_KEY")); raw != "" {
		if b, err := hex.DecodeString(raw); err == nil && len(b) == 32 {
			return b, nil
		}
		if b, err := base64.StdEncoding.DecodeString(raw); err == nil && len(b) == 32 {
			return b, nil
		}
		return nil, errors.New("ZEBRA_FIELD_KEY 必须是 32 字节的 hex 或 base64")
	}
	if secret := strings.TrimSpace(os.Getenv("ZEBRA_SECRET_KEY")); secret != "" {
		sum := sha256.Sum256([]byte(secret))
		return sum[:], nil
	}
	return nil, errors.New("没有 ZEBRA_FIELD_KEY / ZEBRA_SECRET_KEY，凭据字段将以明文存储")
}

// Enabled 是否处于加密模式
func Enabled() bool { return enabled }

// Warn 返回初始化时的问题（没配 key 时用来打印告警）
func Warn() error { return warnErr }

// IsEncrypted 判断字符串是否已经是密文
func IsEncrypted(s string) bool { return strings.HasPrefix(s, prefix) }

// Encrypt 加密；空串与已加密内容原样返回
func Encrypt(s string) string {
	if s == "" || !enabled || IsEncrypted(s) {
		return s
	}
	nonce := make([]byte, aead.NonceSize())
	if _, err := io.ReadFull(rand.Reader, nonce); err != nil {
		// 随机数都读不到时不能静默写明文——那等于悄悄降级了安全属性
		panic(fmt.Sprintf("fieldcrypt: 生成 nonce 失败: %v", err))
	}
	ct := aead.Seal(nil, nonce, []byte(s), nil)
	return prefix + base64.StdEncoding.EncodeToString(append(nonce, ct...))
}

// Decrypt 解密；非密文（历史明文）原样返回
func Decrypt(s string) string {
	if s == "" || !IsEncrypted(s) {
		return s
	}
	if !enabled {
		return s // 没 key 时无法解密，返回原串而不是空值，避免把数据「洗掉」
	}
	raw, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(s, prefix))
	if err != nil {
		return s
	}
	ns := aead.NonceSize()
	if len(raw) < ns {
		return s
	}
	pt, err := aead.Open(nil, raw[:ns], raw[ns:], nil)
	if err != nil {
		return s
	}
	return string(pt)
}
