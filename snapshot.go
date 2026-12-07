package main

import (
	"crypto/aes"
	"crypto/md5"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

func snapshotKey(c config) ([]byte, error) {
	var data []byte
	if c.Version == "3" {
		if len(c.UID) < 9 || len(c.UID) > 10 || strings.Trim(c.UID, "0123456789") != "" {
			return nil, errors.New("V3 UID 必须为 9–10 位数字")
		}
		b, e := os.ReadFile(filepath.Join(c.DataDir, "user_config"))
		if e != nil {
			return nil, e
		}
		b, e = base64.StdEncoding.DecodeString(strings.TrimSpace(string(b)))
		if e != nil {
			return nil, e
		}
		var v struct {
			Salt string `json:"salt"`
		}
		if e = json.Unmarshal(b, &v); e != nil {
			return nil, e
		}
		if len(v.Salt) != 32 {
			return nil, errors.New("salt 无效")
		}
		data = pbkdf([]byte(c.UID+v.Salt), []byte("666DingT"), 1000, 32)
	} else if c.Version == "2" {
		data = []byte(c.UID)
	} else {
		return nil, errors.New("未知数据库版本")
	}
	h := md5.Sum(data)
	return []byte(hex.EncodeToString(h[:])[:16]), nil
}
func checksum(data []byte, little bool, a, b uint32) (uint32, uint32) {
	for i := 0; i < len(data); i += 8 {
		var x, y uint32
		if little {
			x = binary.LittleEndian.Uint32(data[i:])
			y = binary.LittleEndian.Uint32(data[i+4:])
		} else {
			x = binary.BigEndian.Uint32(data[i:])
			y = binary.BigEndian.Uint32(data[i+4:])
		}
		a += x + b
		b += y + a
	}
	return a, b
}
func decryptWAL(wal []byte, key []byte) ([]byte, error) {
	if len(wal) < 32 {
		return nil, errors.New("WAL 头部不完整")
	}
	magic := binary.BigEndian.Uint32(wal)
	if magic != 0x377f0682 && magic != 0x377f0683 {
		return nil, errors.New("WAL 格式不支持")
	}
	little := magic == 0x377f0682
	page := int(binary.BigEndian.Uint32(wal[8:]))
	if page == 1 {
		page = 65536
	}
	if page != 4096 {
		return nil, fmt.Errorf("WAL 页大小不支持: %d", page)
	}
	a, b := checksum(wal[:24], little, 0, 0)
	if a != binary.BigEndian.Uint32(wal[24:]) || b != binary.BigEndian.Uint32(wal[28:]) {
		return nil, errors.New("WAL 头校验失败")
	}
	cipher, e := aes.NewCipher(key)
	if e != nil {
		return nil, e
	}
	out := append([]byte(nil), wal[:32]...)
	oa, ob := a, b
	lastCommit := 32
	for off := 32; off+24+page <= len(wal); off += 24 + page {
		frame := wal[off : off+24+page]
		if string(frame[8:16]) != string(wal[16:24]) {
			break
		}
		a, b = checksum(frame[:8], little, a, b)
		a, b = checksum(frame[24:], little, a, b)
		if a != binary.BigEndian.Uint32(frame[16:]) || b != binary.BigEndian.Uint32(frame[20:]) {
			break
		}
		copyFrame := append([]byte(nil), frame...)
		for i := 24; i < len(copyFrame); i += aes.BlockSize {
			cipher.Decrypt(copyFrame[i:i+aes.BlockSize], copyFrame[i:i+aes.BlockSize])
		}
		oa, ob = checksum(copyFrame[:8], little, oa, ob)
		oa, ob = checksum(copyFrame[24:], little, oa, ob)
		binary.BigEndian.PutUint32(copyFrame[16:], oa)
		binary.BigEndian.PutUint32(copyFrame[20:], ob)
		out = append(out, copyFrame...)
		if binary.BigEndian.Uint32(frame[4:]) != 0 {
			lastCommit = len(out)
		}
	}
	if lastCommit == 32 && len(wal) > 32 {
		return nil, errors.New("WAL 无有效已提交事务")
	}
	return out[:lastCommit], nil
}
func fileHash(path string) ([32]byte, error) {
	f, e := os.Open(path)
	if e != nil {
		return [32]byte{}, e
	}
	defer f.Close()
	h := sha256.New()
	if _, e = io.Copy(h, f); e != nil {
		return [32]byte{}, e
	}
	var sum [32]byte
	copy(sum[:], h.Sum(nil))
	return sum, nil
}
func snapshot(c config, dir string) (string, error) {
	return snapshotDB(c, "dingtalk.db", dir)
}

// snapshotDB 对指定钉钉加密库及其 WAL 做一致性快照并解密到临时目录。
func snapshotDB(c config, dbName, dir string) (string, error) {
	source := filepath.Join(c.DataDir, "DBFiles", dbName)
	walPath := source + "-wal"
	before, e := fileHash(source)
	if e != nil {
		return "", e
	}
	wal, e := os.ReadFile(walPath)
	if e != nil && !os.IsNotExist(e) {
		return "", e
	}
	out := filepath.Join(dir, "db.sqlite")
	if e = decrypt(source, out, c.UID, c.Version, filepath.Join(c.DataDir, "user_config")); e != nil {
		return "", e
	}
	after, e := fileHash(source)
	if e != nil {
		return "", e
	}
	walAfter, e := os.ReadFile(walPath)
	if e != nil && !os.IsNotExist(e) {
		return "", e
	}
	if before != after || sha256.Sum256(wal) != sha256.Sum256(walAfter) {
		return "", errors.New("钉钉数据库正在变化，快照不一致，请稍后重试")
	}
	if len(wal) > 32 {
		key, e := snapshotKey(c)
		if e != nil {
			return "", e
		}
		plain, e := decryptWAL(wal, key)
		if e != nil {
			return "", e
		}
		if e = os.WriteFile(out+"-wal", plain, 0600); e != nil {
			return "", e
		}
	}
	return out, nil
}
