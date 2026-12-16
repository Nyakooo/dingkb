package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
)

// adminSettings 是网页管理模块可编辑的配置，不包含 token。
type adminSettings struct {
	Root    string `json:"root"`
	DataDir string `json:"data_dir"`
	UID     string `json:"uid"`
	Version string `json:"version"`
	Minutes int    `json:"minutes"`
}

type adminSnapshot struct {
	Config adminSettings `json:"config"`
	Status status        `json:"status"`
}

func settingsFrom(c config) adminSettings {
	return adminSettings{Root: c.Root, DataDir: c.DataDir, UID: c.UID, Version: c.Version, Minutes: c.Minutes}
}

func validateSettings(in *adminSettings) string {
	in.Root = strings.TrimSpace(in.Root)
	in.DataDir = strings.TrimSpace(in.DataDir)
	in.UID = strings.TrimSpace(in.UID)
	if in.Root == "" || !filepath.IsAbs(in.Root) {
		return "文档路径必须是绝对路径"
	}
	if in.DataDir == "" || !filepath.IsAbs(in.DataDir) {
		return "钉钉账号目录必须是绝对路径"
	}
	if in.UID == "" {
		return "UID 不能为空"
	}
	if in.Version != "2" && in.Version != "3" {
		return "数据库版本只能是 2 或 3"
	}
	if in.Minutes < 1 || in.Minutes > 1440 {
		return "同步间隔需在 1 到 1440 分钟之间"
	}
	return ""
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	_ = json.NewEncoder(w).Encode(v)
}

func readJSON(w http.ResponseWriter, r *http.Request, v any) bool {
	r.Body = http.MaxBytesReader(w, r.Body, 16<<10)
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if e := dec.Decode(v); e != nil {
		http.Error(w, "请求格式错误", http.StatusBadRequest)
		return false
	}
	return true
}

// detectAccount 自动识别钉钉账号目录、数据库版本与 UID；这些信息不允许手动修改。
func detectAccount(c config) (config, string) {
	dir := strings.TrimSpace(c.DataDir)
	if _, e := os.Stat(filepath.Join(dir, "DBFiles", "dingtalk.db")); dir == "" || e != nil {
		if dirs := discover(); len(dirs) == 1 {
			dir = dirs[0]
		} else if dir == "" {
			return c, "未找到钉钉账号目录，请先登录钉钉客户端"
		}
	}
	version := c.Version
	if strings.HasSuffix(dir, "_v2") {
		version = "2"
	} else if strings.HasSuffix(dir, "_v3") {
		version = "3"
	}
	uid := ""
	if version == "2" {
		uid = strings.TrimSuffix(filepath.Base(dir), "_v2")
	} else {
		uid = discoverUID(dir)
		// 日志已被清理时沿用启动时自动识别的 UID，避免无法保存其他设置。
		if uid == "" && len(c.UID) >= 9 && len(c.UID) <= 10 {
			uid = c.UID
		}
	}
	if uid == "" {
		return c, "无法自动识别当前钉钉账号 UID"
	}
	c.DataDir, c.Version, c.UID = dir, version, uid
	return c, ""
}

// adminGet 返回当前配置与后台状态。
func adminGet(w http.ResponseWriter, r *http.Request) {
	c, e := loadConfig()
	if e != nil {
		http.Error(w, "读取配置失败: "+e.Error(), http.StatusInternalServerError)
		return
	}
	// 账号信息为空或目录已失效时自动重新识别，避免展示过期的值。
	if _, e := os.Stat(filepath.Join(c.DataDir, "DBFiles", "dingtalk.db")); c.UID == "" || c.DataDir == "" || e != nil {
		if detected, msg := detectAccount(c); msg == "" {
			c = detected
			_ = saveConfig(&c)
		}
	}
	s, _ := getStatus()
	writeJSON(w, adminSnapshot{Config: settingsFrom(c), Status: s})
}

// adminSave 保存配置，保留原有 token。
func adminSave(w http.ResponseWriter, r *http.Request) {
	var in adminSettings
	if !readJSON(w, r, &in) {
		return
	}
	c, e := loadConfig()
	if e != nil {
		http.Error(w, "读取配置失败: "+e.Error(), http.StatusInternalServerError)
		return
	}
	c, msg := detectAccount(c)
	if msg != "" {
		http.Error(w, msg, http.StatusBadRequest)
		return
	}
	c.Root, c.Minutes = in.Root, in.Minutes
	if msg = validateSettings(&adminSettings{Root: c.Root, DataDir: c.DataDir, UID: c.UID, Version: c.Version, Minutes: c.Minutes}); msg != "" {
		http.Error(w, msg, http.StatusBadRequest)
		return
	}
	if e = saveConfig(&c); e != nil {
		http.Error(w, "保存配置失败: "+e.Error(), http.StatusInternalServerError)
		return
	}
	writeJSON(w, settingsFrom(c))
}

// adminMetrics 返回系统 CPU/内存与静态资源磁盘占用。
func adminMetricsHandler(w http.ResponseWriter, r *http.Request) {
	c, e := loadConfig()
	if e != nil {
		http.Error(w, "读取配置失败: "+e.Error(), http.StatusInternalServerError)
		return
	}
	refresh := r.URL.Query().Get("refresh") == "1"
	writeJSON(w, adminMetrics{Process: currentProcessUsage(), Disk: currentDiskUsage(c.Root, refresh)})
}

// adminAction 处理后台上线、停止、立即同步和批量压缩。
func adminAction(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Action string `json:"action"`
		Target string `json:"target"`
		Mode   string `json:"mode"`
	}
	if !readJSON(w, r, &in) {
		return
	}
	var err error
	switch in.Action {
	case "start":
		err = startWorkerOutput(false)
	case "stop":
		err = callWorker("stop")
	case "sync":
		err = callWorker("sync")
	case "compress":
		path := "compress"
		var params []string
		if in.Target != "" {
			if !validCompressTarget(in.Target) {
				http.Error(w, "未知压缩目标", http.StatusBadRequest)
				return
			}
			params = append(params, "target="+in.Target)
		}
		if in.Mode != "" {
			if !validCompressMode(in.Mode) {
				http.Error(w, "未知压缩模式", http.StatusBadRequest)
				return
			}
			params = append(params, "mode="+normalizeCompressMode(in.Mode))
		}
		if len(params) > 0 {
			path += "?" + strings.Join(params, "&")
		}
		err = callWorker(path)
	case "compress_stop":
		err = callWorker("compress/stop")
	default:
		http.Error(w, "未知操作", http.StatusBadRequest)
		return
	}
	if err != nil {
		http.Error(w, fmt.Sprintf("%s 失败: %v", in.Action, err), http.StatusConflict)
		return
	}
	writeJSON(w, map[string]bool{"ok": true})
}
