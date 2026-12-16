package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"runtime/debug"
	"sync"
	"time"
)

const address = "127.0.0.1:47639"

type phaseStatus struct {
	Name       string `json:"name"`
	Completed  int    `json:"completed"`
	Total      int    `json:"total"`
	Done       bool   `json:"done"`
	DurationMs int64  `json:"duration_ms,omitempty"`
}

// workerProgress 记录单个压缩线程的累计完成数、当前文件压缩进度、文件名与大小。
type workerProgress struct {
	Completed int    `json:"completed"`
	Percent   int    `json:"percent"`
	File      string `json:"file,omitempty"`
	Size      int64  `json:"size,omitempty"`
}

type status struct {
	Running         bool             `json:"running"`
	Syncing         bool             `json:"syncing"`
	Compressing     bool             `json:"compressing"`
	LastSuccess     string           `json:"last_success"`
	LastError       string           `json:"last_error"`
	Next            string           `json:"next"`
	Count           int              `json:"count"`
	Phase           string           `json:"phase,omitempty"`
	Completed       int              `json:"completed"`
	Total           int              `json:"total"`
	CompressTotal   int              `json:"compress_total"`
	Compressed      int              `json:"compressed"`
	SavedBytes      int64            `json:"saved_bytes"`
	TotalSaved      int64            `json:"total_saved,omitempty"`
	CompressTarget  string           `json:"compress_target,omitempty"`
	CompressMode    string           `json:"compress_mode,omitempty"`
	CompressWorkers []workerProgress `json:"compress_workers,omitempty"`
	Phases          []phaseStatus    `json:"phases,omitempty"`
	WebURL          string           `json:"web_url,omitempty"`
}

// phaseTracker 记录一次同步中各阶段的顺序、完成状态与耗时（同名阶段跨批次复用同一行，不产生重复日志）。
type phaseTracker struct {
	phases    []phaseStatus
	bases     []phaseBatchBase
	activeIdx int
	hasActive bool
	start     time.Time
}

type phaseBatchBase struct {
	completed int
	total     int
}

func (t *phaseTracker) update(name string, completed, total int) {
	now := time.Now()
	if !t.hasActive || t.activeIdx < 0 || t.activeIdx >= len(t.phases) || t.phases[t.activeIdx].Name != name {
		if t.hasActive && t.activeIdx >= 0 && t.activeIdx < len(t.phases) && !t.phases[t.activeIdx].Done {
			t.phases[t.activeIdx].Done = true
			t.phases[t.activeIdx].DurationMs += now.Sub(t.start).Milliseconds()
		}
		idx := -1
		for i := range t.phases {
			if t.phases[i].Name == name {
				idx = i
				break
			}
		}
		if idx == -1 {
			idx = len(t.phases)
			t.phases = append(t.phases, phaseStatus{Name: name})
			t.bases = append(t.bases, phaseBatchBase{})
		} else {
			t.phases[idx].Done = false
			// 同名阶段开启新批次（如分批写入 SQLite 时新一轮从 0 开始）则累加到既有总数，避免进度倒退。
			if total > 0 && t.phases[idx].Total > 0 && completed == 0 {
				t.bases[idx].completed = t.phases[idx].Completed
				t.bases[idx].total = t.phases[idx].Total
			}
		}
		t.activeIdx = idx
		t.hasActive = true
		t.start = now
	}
	p := &t.phases[t.activeIdx]
	base := t.bases[t.activeIdx]
	if total > 0 {
		nextCompleted := base.completed + completed
		nextTotal := base.total + total
		if nextCompleted >= p.Completed {
			p.Completed = nextCompleted
		}
		p.Total = nextTotal
	} else if completed >= p.Completed {
		p.Completed = completed
		p.Total = 0
	}
}

func (t *phaseTracker) finish() {
	if t.hasActive && t.activeIdx >= 0 && t.activeIdx < len(t.phases) && !t.phases[t.activeIdx].Done {
		t.phases[t.activeIdx].Done = true
		t.phases[t.activeIdx].DurationMs += time.Since(t.start).Milliseconds()
	}
	t.hasActive = false
}

func callWorker(action string) error {
	c, e := loadConfig()
	if e != nil {
		return e
	}
	req, e := http.NewRequest("POST", "http://"+address+"/"+action, nil)
	if e != nil {
		return e
	}
	req.Header.Set("Authorization", c.Token)
	client := http.Client{Timeout: 2 * time.Second}
	resp, e := client.Do(req)
	if e != nil {
		return fmt.Errorf("后台进程未运行: %w", e)
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return fmt.Errorf("后台请求失败: %s", resp.Status)
	}
	return nil
}
func commandWorker(action string) error {
	return commandWorkerOutput(action, true)
}
func commandWorkerOutput(action string, output bool) error {
	if e := callWorker(action); e != nil {
		return e
	}
	if action == "stop" {
		for i := 0; i < 300; i++ {
			if callWorker("ping") != nil {
				if output {
					fmt.Println("后台进程已停止")
				}
				return nil
			}
			time.Sleep(100 * time.Millisecond)
		}
		return errors.New("后台仍在完成当前同步，请稍后使用 status 查看")
	}
	if output {
		fmt.Println(map[string]string{"stop": "停止请求已发送", "sync": "同步请求已发送"}[action])
	}
	return nil
}
func printStatus() error {
	c, e := loadConfig()
	if e != nil {
		return e
	}
	req, _ := http.NewRequest("GET", "http://"+address+"/status", nil)
	req.Header.Set("Authorization", c.Token)
	client := http.Client{Timeout: 2 * time.Second}
	r, e := client.Do(req)
	if e != nil {
		fmt.Println("状态：未运行")
		b, err := os.ReadFile(filepath.Join(configDir(), "status.json"))
		if err == nil {
			var previous status
			if json.Unmarshal(b, &previous) == nil {
				fmt.Printf("上次成功：%s\n最近新增：%d\n最近错误：%s\n", previous.LastSuccess, previous.Count, previous.LastError)
			}
		}
		return nil
	}
	defer r.Body.Close()
	if r.StatusCode != 200 {
		return errors.New("无法验证后台进程")
	}
	var s status
	if e = json.NewDecoder(r.Body).Decode(&s); e != nil {
		return e
	}
	fmt.Printf("状态：运行中（同步中：%v）\n%s\n", s.Syncing, formatProgress(s))
	if s.WebURL != "" {
		fmt.Printf("网页地址：%s\n", s.WebURL)
	}
	fmt.Printf("开放服务：http://%s/api/v1  |  MCP: http://%s/mcp\n", address, address)
	fmt.Printf("上次成功：%s\n下次同步：%s\n最近新增：%d\n最近错误：%s\n", s.LastSuccess, s.Next, s.Count, s.LastError)
	return nil
}
func printStartBanner(c config, st status, alreadyRunning bool) {
	webURL := st.WebURL
	if webURL == "" {
		webURL = fmt.Sprintf("http://127.0.0.1:%d/", webPort)
	}
	if alreadyRunning {
		fmt.Println("DingKB 后台服务已在运行中：")
	} else {
		fmt.Println("✓ DingKB 后台服务已启动（定时同步 + 本地网页 + RESTful/MCP）")
	}
	fmt.Printf("  本地网页：%s\n", webURL)
	fmt.Printf("  RESTful ：http://%s/api/v1\n", address)
	fmt.Printf("  MCP HTTP：http://%s/mcp\n", address)
	fmt.Printf("  同步周期：每 %d 分钟\n", c.Minutes)
	fmt.Println("提示：运行 dingkb web 可随时打开网页，dingkb stop 停止全部后台服务。")
}
const workerLogMaxBytes = 2 << 20

func workerLogPath() string {
	return filepath.Join(configDir(), "worker.log")
}

func openWorkerLog() *os.File {
	dir := configDir()
	if err := os.MkdirAll(dir, 0700); err != nil {
		return nil
	}
	p := workerLogPath()
	flag := os.O_CREATE | os.O_WRONLY | os.O_APPEND
	if info, err := os.Stat(p); err == nil && info.Size() > workerLogMaxBytes {
		flag = os.O_CREATE | os.O_WRONLY | os.O_TRUNC
	}
	f, err := os.OpenFile(p, flag, 0600)
	if err != nil {
		return nil
	}
	return f
}

func logWorker(format string, args ...any) {
	fmt.Fprintf(os.Stderr, "%s [worker pid=%d] "+format+"\n", append([]any{time.Now().Format(time.RFC3339), os.Getpid()}, args...)...)
}

func safeSyncOnceProgress(ctx context.Context, c config, progress func(string, int, int)) (n int, err error) {
	defer func() {
		if r := recover(); r != nil {
			logWorker("同步任务发生 panic: %v\n%s", r, debug.Stack())
			err = fmt.Errorf("同步内部异常: %v", r)
		}
	}()
	return syncOnceProgress(ctx, c, progress)
}

func safeRunCompression(ctx context.Context, c config, mu *sync.Mutex, st *status, req compressRequest) {
	defer func() {
		if r := recover(); r != nil {
			logWorker("压缩任务发生 panic: %v\n%s", r, debug.Stack())
			mu.Lock()
			st.Compressing = false
			st.Phase = "压缩失败"
			st.LastError = fmt.Sprintf("压缩内部异常: %v", r)
			snapshot := *st
			mu.Unlock()
			_ = atomicJSON(filepath.Join(configDir(), "status.json"), snapshot)
		}
	}()
	runCompression(ctx, c, mu, st, req)
}

func startWorker() error {
	return startWorkerOutput(true)
}
func startWorkerOutput(output bool) error {
	c, e := loadConfig()
	if e != nil {
		return e
	}
	if c.Root == "" || c.DataDir == "" || c.UID == "" || c.Token == "" {
		return errors.New("请先运行 dingkb，完成并保存设置")
	}
	if callWorker("ping") == nil {
		if output {
			st, _ := getStatus()
			printStartBanner(c, st, true)
			return nil
		}
		return errors.New("后台进程已经运行")
	}
	exe, e := os.Executable()
	if e != nil {
		return e
	}
	logFile := openWorkerLog()
	if logFile != nil {
		defer logFile.Close()
	}
	if e = startDetachedWorker(exe, logFile); e != nil {
		return e
	}
	for i := 0; i < 40; i++ {
		time.Sleep(100 * time.Millisecond)
		if callWorker("ping") == nil {
			if output {
				st, _ := getStatus()
				printStartBanner(c, st, false)
			}
			return nil
		}
	}
	return fmt.Errorf("后台进程启动失败，请检查端口 47639 或日志 %s", workerLogPath())
}
func worker() error {
	if logFile := openWorkerLog(); logFile != nil {
		redirectWorkerStderr(logFile)
		defer logFile.Close()
	}
	defer func() {
		if r := recover(); r != nil {
			logWorker("后台主循环发生未捕获 panic: %v\n%s", r, debug.Stack())
			panic(r)
		}
	}()
	c, e := loadConfig()
	if e != nil {
		logWorker("读取配置失败: %v", e)
		return e
	}
	if c.Token == "" || c.Minutes < 1 {
		logWorker("配置无效: token_empty=%v minutes=%d", c.Token == "", c.Minutes)
		return errors.New("配置无效")
	}
	listener, e := net.Listen("tcp", address)
	if e != nil {
		logWorker("监听 %s 失败: %v", address, e)
		return e
	}
	defer listener.Close()
	logWorker("后台服务已启动 (version=%s, ppid=%d, api=%s)", appVersion, os.Getppid(), address)
	var mu sync.Mutex
	st := status{Running: true}
	if b, err := os.ReadFile(filepath.Join(configDir(), "status.json")); err == nil {
		_ = json.Unmarshal(b, &st)
		st.Running = true
		st.Syncing = false
		st.Compressing = false
	}
	done := make(chan struct{})
	var stopOnce sync.Once
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	requests := make(chan struct{}, 1)
	compressRequests := make(chan compressRequest, 1)
	var compressCancel context.CancelFunc
	mux := http.NewServeMux()
	auth := func(w http.ResponseWriter, r *http.Request) bool {
		if r.Header.Get("Authorization") != c.Token {
			http.Error(w, "forbidden", 403)
			return false
		}
		return true
	}
	mux.HandleFunc("/ping", func(w http.ResponseWriter, r *http.Request) {
		if auth(w, r) {
			w.WriteHeader(200)
		}
	})
	mux.HandleFunc("/status", func(w http.ResponseWriter, r *http.Request) {
		if auth(w, r) {
			mu.Lock()
			defer mu.Unlock()
			json.NewEncoder(w).Encode(st)
		}
	})
	mux.HandleFunc("/sync", func(w http.ResponseWriter, r *http.Request) {
		if auth(w, r) {
			select {
			case requests <- struct{}{}:
			default:
			}
			w.WriteHeader(200)
		}
	})
	mux.HandleFunc("/compress", func(w http.ResponseWriter, r *http.Request) {
		if auth(w, r) {
			target := r.URL.Query().Get("target")
			if target != "" && !validCompressTarget(target) {
				http.Error(w, "未知压缩目标", http.StatusBadRequest)
				return
			}
			mode := r.URL.Query().Get("mode")
			if !validCompressMode(mode) {
				http.Error(w, "未知压缩模式", http.StatusBadRequest)
				return
			}
			select {
			case compressRequests <- compressRequest{target: target, mode: normalizeCompressMode(mode)}:
			default:
			}
			w.WriteHeader(200)
		}
	})
	mux.HandleFunc("/compress/stop", func(w http.ResponseWriter, r *http.Request) {
		if auth(w, r) {
			mu.Lock()
			if compressCancel != nil {
				compressCancel()
			}
			mu.Unlock()
			w.WriteHeader(200)
		}
	})
	mux.HandleFunc("/stop", func(w http.ResponseWriter, r *http.Request) {
		if auth(w, r) {
			logWorker("收到停止请求，准备退出")
			stopOnce.Do(func() { close(done); cancel() })
			w.WriteHeader(200)
		}
	})
	if readDB, err := openReadOnlyStore(c.Root); err == nil {
		defer readDB.Close()
		registerWorkerServiceRoutes(mux, readDB, c.Token)
		if webRoot, err := os.OpenRoot(c.Root); err == nil {
			defer webRoot.Close()
			webListener, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", webPort))
			if err != nil {
				webListener, err = net.Listen("tcp", "127.0.0.1:0")
			}
			if err == nil {
				defer webListener.Close()
				mu.Lock()
				st.WebURL = "http://" + webListener.Addr().String() + "/"
				mu.Unlock()
				webServer := &http.Server{
					Handler:           webHandlerWithToken(webRoot, readDB, c.UID, c.Token),
					ReadHeaderTimeout: 5 * time.Second,
				}
				go webServer.Serve(webListener)
				defer func() {
					shutCtx, shutCancel := context.WithTimeout(context.Background(), 2*time.Second)
					defer shutCancel()
					_ = webServer.Shutdown(shutCtx)
				}()
			}
		}
	}
	server := &http.Server{Handler: mux, ReadHeaderTimeout: 3 * time.Second}
	go server.Serve(listener)
	defer func() {
		shutCtx, shutCancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer shutCancel()
		_ = server.Shutdown(shutCtx)
	}()
	interval := time.Duration(c.Minutes) * time.Minute
	timer := time.NewTimer(0)
	defer timer.Stop()
	for {
		select {
		case <-done:
			logWorker("后台服务已正常退出")
			return nil
		case <-timer.C:
		case <-requests:
			if !timer.Stop() {
				select {
				case <-timer.C:
				default:
				}
			}
		case req := <-compressRequests:
			cctx, ccancel := context.WithCancel(ctx)
			mu.Lock()
			compressCancel = ccancel
			mu.Unlock()
			safeRunCompression(cctx, c, &mu, &st, req)
			ccancel()
			mu.Lock()
			compressCancel = nil
			mu.Unlock()
			continue
		}
		mu.Lock()
		st.Syncing = true
		st.Compressing = false
		st.Phase, st.Completed, st.Total = "准备同步", 0, 0
		st.Count, st.LastError, st.Next = 0, "", ""
		st.Phases = nil
		tracker := phaseTracker{}
		mu.Unlock()
		n, e := safeSyncOnceProgress(ctx, c, func(phase string, completed, total int) {
			mu.Lock()
			tracker.update(phase, completed, total)
			st.Phase, st.Completed, st.Total = phase, completed, total
			st.Phases = append([]phaseStatus(nil), tracker.phases...)
			mu.Unlock()
		})
		mu.Lock()
		if e == nil {
			tracker.finish()
		}
		st.Phases = append([]phaseStatus(nil), tracker.phases...)
		st.Syncing = false
		st.Count = n
		if errors.Is(e, context.Canceled) {
			st.Phase = "已停止"
			st.LastError = "同步已停止，下次启动将继续"
		} else if e != nil {
			st.Phase = "同步失败"
			st.LastError = e.Error()
		} else {
			st.Phase = "同步完成"
			st.LastError = ""
			st.LastSuccess = time.Now().Format(time.RFC3339)
		}
		st.Next = time.Now().Add(interval).Format(time.RFC3339)
		snapshot := st
		mu.Unlock()
		_ = atomicJSON(filepath.Join(configDir(), "status.json"), snapshot)
		timer.Reset(interval)
	}
}
func syncOnce(c config) (int, error) {
	return syncOnceContext(context.Background(), c)
}
func syncOnceContext(ctx context.Context, c config) (int, error) {
	return syncOnceProgress(ctx, c, nil)
}
func syncOnceProgress(ctx context.Context, c config, progress func(string, int, int)) (int, error) {
	if progress != nil {
		progress("创建并校验数据库快照", 0, 0)
	}
	tmp, e := os.MkdirTemp("", "dingkb-sync-*")
	if e != nil {
		return 0, e
	}
	defer os.RemoveAll(tmp)
	out, e := snapshot(c, tmp)
	if e != nil {
		return 0, e
	}
	s, e := openChatDB(out)
	if e != nil {
		return 0, e
	}
	defer s.db.Close()
	return syncSQLite(ctx, c, s, progress)
}
