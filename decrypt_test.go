package main

import (
	"bytes"
	"crypto/aes"
	"crypto/md5"
	"encoding/hex"
	"os"
	"path/filepath"
	"testing"
)

func encryptTestV2(t *testing.T, uid string, plain []byte) []byte {
	t.Helper()
	sum := md5.Sum([]byte(uid))
	key := []byte(hex.EncodeToString(sum[:])[:16])
	c, err := aes.NewCipher(key)
	if err != nil {
		t.Fatal(err)
	}
	out := append([]byte(nil), plain...)
	for i := 0; i+aes.BlockSize <= len(out); i += aes.BlockSize {
		c.Encrypt(out[i:i+aes.BlockSize], out[i:i+aes.BlockSize])
	}
	return out
}

func TestDecryptRejectsTruncatedTailPage(t *testing.T) {
	dir := t.TempDir()
	const uid = "123456789"
	plain := make([]byte, 8192)
	copy(plain, "SQLite format 3\x00")
	for i := 16; i < len(plain); i++ {
		plain[i] = byte(i % 251)
	}
	enc := encryptTestV2(t, uid, plain)

	// 1. Valid 2-page file decrypts identically.
	inValid := filepath.Join(dir, "valid.db")
	outValid := filepath.Join(dir, "valid_out.db")
	if err := os.WriteFile(inValid, enc, 0600); err != nil {
		t.Fatal(err)
	}
	if err := decrypt(inValid, outValid, uid, "2", ""); err != nil {
		t.Fatalf("合法加密库解密失败: %v", err)
	}
	got, err := os.ReadFile(outValid)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, plain) {
		t.Fatalf("解密明文与原始数据不一致")
	}

	// 2. Truncated tail page (4096 + 128 bytes) must fail and not emit output file.
	inTrunc := filepath.Join(dir, "trunc.db")
	outTrunc := filepath.Join(dir, "trunc_out.db")
	if err := os.WriteFile(inTrunc, enc[:4096+128], 0600); err != nil {
		t.Fatal(err)
	}
	if err := decrypt(inTrunc, outTrunc, uid, "2", ""); err == nil {
		t.Fatalf("截断尾页理应报错，但返回了 nil")
	}
	if _, err := os.Stat(outTrunc); !os.IsNotExist(err) {
		t.Fatalf("失败时不应残留输出文件: %v", err)
	}
}
