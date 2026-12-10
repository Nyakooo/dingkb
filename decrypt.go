package main

import (
	"bufio"
	"crypto/aes"
	"crypto/hmac"
	"crypto/md5"
	"crypto/sha1"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
)

func pbkdf(password, salt []byte, iterations, length int) []byte {
	var out []byte
	for block := uint32(1); len(out) < length; block++ {
		h := hmac.New(sha1.New, password)
		h.Write(salt)
		var n [4]byte
		binary.BigEndian.PutUint32(n[:], block)
		h.Write(n[:])
		u := h.Sum(nil)
		t := append([]byte(nil), u...)
		for i := 1; i < iterations; i++ {
			h = hmac.New(sha1.New, password)
			h.Write(u)
			u = h.Sum(nil)
			for j := range t {
				t[j] ^= u[j]
			}
		}
		out = append(out, t...)
	}
	return out[:length]
}
func decrypt(input, output, uid, version, config string) error {
	if uid == "" {
		return errors.New("需要 -uid")
	}
	var material []byte
	if version == "3" {
		if len(uid) < 9 || len(uid) > 10 || strings.Trim(uid, "0123456789") != "" {
			return errors.New("V3 UID 必须是 9–10 位数字")
		}
		b, e := os.ReadFile(config)
		if e != nil {
			return e
		}
		b, e = base64.StdEncoding.DecodeString(strings.TrimSpace(string(b)))
		if e != nil {
			return e
		}
		var c struct {
			Salt string `json:"salt"`
		}
		if e = json.Unmarshal(b, &c); e != nil {
			return e
		}
		if len(c.Salt) != 32 {
			return errors.New("user_config salt 无效")
		}
		if _, e = hex.DecodeString(c.Salt); e != nil {
			return e
		}
		material = pbkdf([]byte(uid+c.Salt), []byte("666DingT"), 1000, 32)
	} else if version == "2" {
		material = []byte(uid)
	} else {
		return errors.New("version 只能是 2 或 3")
	}
	sum := md5.Sum(material)
	key := []byte(hex.EncodeToString(sum[:])[:16])
	cipher, e := aes.NewCipher(key)
	if e != nil {
		return e
	}
	if filepath.Clean(input) == filepath.Clean(output) {
		return errors.New("输入和输出不能相同")
	}
	in, e := os.Open(input)
	if e != nil {
		return e
	}
	defer in.Close()
	if _, e = os.Stat(output); e == nil {
		return errors.New("输出文件已存在")
	} else if !os.IsNotExist(e) {
		return e
	}
	tmp, e := os.CreateTemp(filepath.Dir(output), ".decrypt-*")
	if e != nil {
		return e
	}
	name := tmp.Name()
	defer os.Remove(name)
	defer tmp.Close()
	buf := make([]byte, 4096)
	reader := bufio.NewReaderSize(in, 1<<20)
	writer := bufio.NewWriterSize(tmp, 1<<20)
	first := true
	for {
		n, err := io.ReadFull(reader, buf)
		if err == io.EOF {
			break
		}
		if err == io.ErrUnexpectedEOF {
			return errors.New("解密失败：加密数据库页不完整（非 4096 字节整数倍）")
		}
		if err != nil {
			return err
		}
		for i := 0; i < n; i += aes.BlockSize {
			cipher.Decrypt(buf[i:i+aes.BlockSize], buf[i:i+aes.BlockSize])
		}
		if first {
			if string(buf[:16]) != "SQLite format 3\x00" {
				return errors.New("解密失败：SQLite 文件头不匹配，请检查 UID 和 salt")
			}
			first = false
		}
		if _, e = writer.Write(buf[:n]); e != nil {
			return e
		}
	}
	if first {
		return errors.New("数据库为空")
	}
	if e = writer.Flush(); e != nil {
		return e
	}
	if e = tmp.Close(); e != nil {
		return e
	}
	return os.Rename(name, output)
}
