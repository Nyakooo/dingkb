package main

import (
	"context"
	"database/sql"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"strings"
	"sync"
	"sync/atomic"
)

type compressSummary struct {
	Total      int
	Compressed int
	Saved      int64
}

// compressSource 描述一类需要批量压缩的资源文件及其状态记录位置。
type compressSource struct {
	target    string
	table     string
	key       string
	where     string
	whereAll  string
	phase     string
	label     string
}

const imageExtWhere = `(lower(local_path) LIKE '%.png' OR lower(local_path) LIKE '%.jpg' OR lower(local_path) LIKE '%.jpeg' OR lower(local_path) LIKE '%.webp')`

var compressSources = []compressSource{
	{target: "assets", table: "assets", key: "id", where: `kind='image' AND lower(local_path) LIKE '%.png'`, whereAll: `kind='image' AND ` + imageExtWhere, phase: "压缩原始资源", label: "原始资源"},
	{target: "thumbnails", table: "thumbnails", key: "asset_id", where: `lower(local_path) LIKE '%.png'`, whereAll: imageExtWhere, phase: "压缩缩略图", label: "缩略图"},
	{target: "avatars", table: "avatars", key: "uid", where: `lower(local_path) LIKE '%.png'`, whereAll: imageExtWhere, phase: "压缩头像", label: "头像"},
}

// validCompressTarget 判断目标是否是可单独压缩的资源类别。
func validCompressTarget(target string) bool {
	for _, src := range compressSources {
		if src.target == target {
			return true
		}
	}
	return false
}

// compressLabel 返回压缩目标的中文名称，target 为空表示全部类别。
func compressLabel(target string) string {
	for _, src := range compressSources {
		if src.target == target {
			return src.label
		}
	}
	return "全部资源"
}

// compressAssets 批量无损压缩指定类别的 PNG，target 为空时压缩全部类别。
func compressAssets(ctx context.Context, db *sql.DB, root, target string, progress func(string, int, int, []workerProgress)) (compressSummary, error) {
	return compressAssetsWithMode(ctx, db, root, target, "", progress)
}

// compressAssetsWithMode 按模式（lossless / smart / extreme）批量压缩 PNG/JPEG/WebP；mode 为空时保持旧版 PNG 原地无损。
func compressAssetsWithMode(ctx context.Context, db *sql.DB, root, target, mode string, progress func(string, int, int, []workerProgress)) (compressSummary, error) {
	var sum compressSummary
	for _, src := range compressSources {
		if target != "" && src.target != target {
			continue
		}
		if e := ctx.Err(); e != nil {
			return sum, e
		}
		n, e := compressTableMode(ctx, db, root, src, mode, progress)
		sum.Total += n.Total
		sum.Compressed += n.Compressed
		sum.Saved += n.Saved
		if e != nil {
			return sum, e
		}
	}
	return sum, nil
}

func optStatusFilterForMode(mode string) string {
	switch mode {
	case compressModeLossless:
		return `opt_status IN ('','done','skip')`
	case compressModeSmart:
		return `opt_status IN ('','done','skip','done-v2','skip-v2','lossless','skip-lossless')`
	case compressModeExtreme:
		// 已经有损编码过的图片（lossy-smart / lossy-extreme）永不重复编码。
		return `opt_status IN ('','done','skip','done-v2','skip-v2','lossless','skip-lossless','lossless-smart','skip-smart')`
	default:
		return `opt_status IN ('','done','skip')`
	}
}

// compressTableMode 压缩单类资源中尚未处理过的图片，并把结果与新路径写回数据库。
func compressTableMode(ctx context.Context, db *sql.DB, root string, src compressSource, mode string, progress func(string, int, int, []workerProgress)) (compressSummary, error) {
	type item struct{ key, path string }
	var list []item
	where := src.where
	if mode != "" {
		where = src.whereAll
	}
	rows, e := db.Query(`SELECT ` + src.key + `,local_path FROM ` + src.table + ` WHERE local_path<>'' AND ` + optStatusFilterForMode(mode) + ` AND ` + where)
	if e != nil {
		return compressSummary{}, e
	}
	for rows.Next() {
		var v item
		if e = rows.Scan(&v.key, &v.path); e != nil {
			rows.Close()
			return compressSummary{}, e
		}
		list = append(list, v)
	}
	e = rows.Err()
	rows.Close()
	if e != nil {
		return compressSummary{}, e
	}
	total := len(list)
	if total == 0 {
		return compressSummary{}, nil
	}
	workers := compressWorkers()
	if workers > total {
		workers = total
	}
	if workers < 1 {
		workers = 1
	}

	var done, compressed, saved atomic.Int64
	type workerSlot struct {
		completed atomic.Int64
		percent   atomic.Int64
		size      atomic.Int64
		file      atomic.Value // string
	}
	slots := make([]workerSlot, workers)
	for i := range slots {
		slots[i].file.Store("")
	}
	snapshot := func() []workerProgress {
		out := make([]workerProgress, workers)
		for i := range out {
			out[i] = workerProgress{
				Completed: int(slots[i].completed.Load()),
				Percent:   int(slots[i].percent.Load()),
				File:      slots[i].file.Load().(string),
				Size:      slots[i].size.Load(),
			}
		}
		return out
	}
	report := func() {
		if progress != nil {
			progress(src.phase, int(done.Load()), total, snapshot())
		}
	}
	if progress != nil {
		progress(src.phase, 0, total, snapshot())
	}

	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	var once sync.Once
	var firstErr error
	fail := func(err error) {
		once.Do(func() {
			firstErr = err
			cancel()
		})
	}
	var next atomic.Int64
	var wg sync.WaitGroup
	for w := 0; w < workers; w++ {
		w := w
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				i := int(next.Add(1)) - 1
				if i >= total || ctx.Err() != nil {
					return
				}
				v := list[i]
				abs := filepath.Join(root, filepath.FromSlash(v.path))
				valid := fs.ValidPath(v.path) && !strings.ContainsAny(v.path, `\:`)
				var info fs.FileInfo
				var statErr error
				if valid {
					info, statErr = os.Stat(abs)
				}
				// 每开始一个文件都从 0 重新计算进度条，并展示当前处理的文件名与大小。
				slots[w].size.Store(0)
				if statErr == nil && info != nil && info.Mode().IsRegular() {
					slots[w].size.Store(info.Size())
				}
				slots[w].percent.Store(0)
				slots[w].file.Store(filepath.Base(v.path))
				report()
				state := "skip-v2"
				if mode != "" {
					state = "skip-" + mode
				}
				savedBytes := int64(0)
				newRelPath := v.path
				var newAbsPath string
				var pathChanged bool

				if !valid {
					state = "failed"
				} else if statErr != nil || !info.Mode().IsRegular() {
					state = "missing"
				} else if mode == "" {
					if n, ok, err := optimizePNGFileStatsProgress(abs, func(p int) {
						if slots[w].percent.Swap(int64(p)) != int64(p) {
							report()
						}
					}); err != nil {
						state = "failed"
					} else if ok {
						state = "done-v2"
						savedBytes = n
						compressed.Add(1)
						saved.Add(n)
					}
				} else {
					rawBytes, readErr := os.ReadFile(abs)
					if readErr != nil {
						state = "failed"
					} else if out, err := compressImageBytes(rawBytes, filepath.Ext(abs), src.target, mode, func(p int) {
						if slots[w].percent.Swap(int64(p)) != int64(p) {
							report()
						}
					}); err != nil {
						state = "failed"
					} else if out.Replaced {
						if writtenAbs, changed, werr := replaceImageFileAtomically(abs, out.Ext, out.Data); werr != nil {
							state = "failed"
						} else {
							newAbsPath = writtenAbs
							pathChanged = changed
							if changed {
								if rel, rerr := filepath.Rel(root, writtenAbs); rerr == nil {
									newRelPath = filepath.ToSlash(rel)
								}
							}
							state = out.Status
							savedBytes = out.SavedBytes
							compressed.Add(1)
							saved.Add(out.SavedBytes)
						}
					} else {
						state = out.Status
					}
				}
				if _, err := db.Exec(`UPDATE `+src.table+` SET local_path=?,opt_status=?,opt_saved=opt_saved+? WHERE `+src.key+`=?`, newRelPath, state, savedBytes, v.key); err != nil {
					if pathChanged && newAbsPath != "" {
						_ = os.Remove(newAbsPath)
					}
					fail(err)
					return
				}
				if pathChanged {
					cleanupStalePath(abs, newAbsPath)
				}
				slots[w].percent.Store(100)
				slots[w].completed.Add(1)
				if n := done.Add(1); n%64 == 0 {
					// 定期把已释放页归还操作系统，避免大批量压缩期间 Windows 工作集持续爬升。
					debug.FreeOSMemory()
				}
				report()
			}
		}()
	}
	wg.Wait()
	sum := compressSummary{Total: total, Compressed: int(compressed.Load()), Saved: saved.Load()}
	if firstErr != nil {
		return sum, firstErr
	}
	if e := ctx.Err(); e != nil {
		return sum, e
	}
	return sum, nil
}

type compressRequest struct {
	target string
	mode   string
}

// runCompression 在后台进程中执行一次批量压缩，并把进度写入共享状态。
func runCompression(ctx context.Context, c config, mu *sync.Mutex, st *status, req compressRequest) {
	// 批量压缩期间启用软内存上限，并在结束后主动清理 sync.Pool 与归还系统内存，防止内存持续堆积。
	prevLimit := debug.SetMemoryLimit(compressMemoryLimitBytes)
	defer func() {
		debug.SetMemoryLimit(prevLimit)
		runtime.GC()
		runtime.GC()
		debug.FreeOSMemory()
	}()
	mode := normalizeCompressMode(req.mode)
	mu.Lock()
	st.Compressing = true
	st.Phases = nil
	st.CompressTarget = compressLabel(req.target)
	st.CompressMode = compressModeLabel(mode)
	st.Phase, st.Completed, st.Total = "准备压缩", 0, 0
	st.CompressTotal, st.Compressed, st.SavedBytes = 0, 0, 0
	st.CompressWorkers = nil
	tracker := phaseTracker{}
	mu.Unlock()

	db, e := openStore(c.Root)
	if e != nil {
		mu.Lock()
		st.Compressing = false
		st.Phase = "压缩失败"
		st.LastError = e.Error()
		mu.Unlock()
		return
	}
	defer db.Close()

	sum, e := compressAssetsWithMode(ctx, db, c.Root, req.target, mode, func(phase string, completed, total int, workers []workerProgress) {
		mu.Lock()
		tracker.update(phase, completed, total)
		st.Phase, st.Completed, st.Total = phase, completed, total
		st.CompressWorkers = workers
		st.Phases = append([]phaseStatus(nil), tracker.phases...)
		mu.Unlock()
	})

	// 累计已节省字节数（跨多次压缩），与磁盘实际状态对应。
	var totalSaved int64
	for _, src := range compressSources {
		if req.target != "" && src.target != req.target {
			continue
		}
		var n int64
		if err := db.QueryRow(`SELECT coalesce(sum(opt_saved),0) FROM ` + src.table).Scan(&n); err == nil {
			totalSaved += n
		}
	}

	mu.Lock()
	if e == nil {
		tracker.finish()
	}
	st.Phases = append([]phaseStatus(nil), tracker.phases...)
	st.Compressing = false
	st.CompressTotal, st.Compressed, st.SavedBytes = sum.Total, sum.Compressed, sum.Saved
	st.TotalSaved = totalSaved
	switch {
	case errors.Is(e, context.Canceled):
		st.Phase = "已停止"
	case e != nil:
		st.Phase = "压缩失败"
		st.LastError = e.Error()
	default:
		st.Phase = "压缩完成"
		st.LastError = ""
	}
	snapshot := st
	mu.Unlock()
	// 持久化压缩结果，避免后台重启后丢失累计节省等状态。
	_ = atomicJSON(filepath.Join(configDir(), "status.json"), snapshot)
}
