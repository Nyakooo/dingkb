package main

import (
	"bytes"
	"crypto/aes"
	"encoding/binary"
	"testing"
)

func TestDecryptWAL(t *testing.T) {
	key := []byte("0123456789abcdef")
	cipher, _ := aes.NewCipher(key)
	plain := make([]byte, 4096)
	copy(plain, []byte("SQLite format 3\x00"))
	enc := make([]byte, len(plain))
	for i := 0; i < len(plain); i += 16 {
		cipher.Encrypt(enc[i:i+16], plain[i:i+16])
	}
	wal := make([]byte, 32+24+4096)
	binary.BigEndian.PutUint32(wal, 0x377f0682)
	binary.BigEndian.PutUint32(wal[4:], 3007000)
	binary.BigEndian.PutUint32(wal[8:], 4096)
	binary.BigEndian.PutUint32(wal[16:], 123)
	binary.BigEndian.PutUint32(wal[20:], 456)
	a, b := checksum(wal[:24], true, 0, 0)
	binary.BigEndian.PutUint32(wal[24:], a)
	binary.BigEndian.PutUint32(wal[28:], b)
	f := wal[32:]
	binary.BigEndian.PutUint32(f, 1)
	binary.BigEndian.PutUint32(f[4:], 1)
	copy(f[8:16], wal[16:24])
	copy(f[24:], enc)
	a, b = checksum(f[:8], true, a, b)
	a, b = checksum(f[24:], true, a, b)
	binary.BigEndian.PutUint32(f[16:], a)
	binary.BigEndian.PutUint32(f[20:], b)
	got, e := decryptWAL(wal, key)
	if e != nil || !bytes.Equal(got[56:], plain) {
		t.Fatal("解密或验证失败", e)
	}
	wal[55] ^= 1
	if _, e = decryptWAL(wal, key); e == nil {
		t.Fatal("损坏的 WAL 应被拒绝")
	}
}
