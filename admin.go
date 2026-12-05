package main

import (
	"encoding/json"
	"fmt"
	"net/http"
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

// adminGet 返回当前配置与后台状态。
func adminGet(w http.ResponseWriter, r *http.Request) {
	c, e := loadConfig()
	if e != nil {
		http.Error(w, "读取配置失败: "+e.Error(), http.StatusInternalServerError)
		return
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
	if msg := validateSettings(&in); msg != "" {
		http.Error(w, msg, http.StatusBadRequest)
		return
	}
	c, e := loadConfig()
	if e != nil {
		http.Error(w, "读取配置失败: "+e.Error(), http.StatusInternalServerError)
		return
	}
	c.Root, c.DataDir, c.UID, c.Version, c.Minutes = in.Root, in.DataDir, in.UID, in.Version, in.Minutes
	if e = saveConfig(&c); e != nil {
		http.Error(w, "保存配置失败: "+e.Error(), http.StatusInternalServerError)
		return
	}
	writeJSON(w, settingsFrom(c))
}

// adminAction 处理后台上线、停止和立即同步。
func adminAction(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Action string `json:"action"`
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
