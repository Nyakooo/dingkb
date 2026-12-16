package main

import (
	"context"
	"database/sql"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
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
	target string
	table  string
	key    string
	where  string
	phase  string
	label  string
}

var compressSources = []compressSource{
	{target: "assets", table: "assets", key: "id", where: `kind='image' AND lower(local_path) LIKE '%.png'`, phase: "压缩原始资源", label: "原始资源"},
	{target: "thumbnails", table: "thumbnails", key: "asset_id", where: `lower(local_path) LIKE '%.png'`, phase: "压缩缩略图", label: "缩略图"},
	{target: "avatars", table: "avatars", key: "uid", where: `lower(local_path) LIKE '%.png'`, phase: "压缩头像", label: "头像"},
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
	var sum compressSummary
	for _, src := range compressSources {
		if target != "" && src.target != target {
			continue
		}
		if e := ctx.Err(); e != nil {
			return sum, e
		}
		n, e := compressTable(ctx, db, root, src, progress)
		sum.Total += n.Total
		sum.Compressed += n.Compressed
		sum.Saved += n.Saved
		if e != nil {
			return sum, e
		}
	}
	return sum, nil
}

// compressTable 压缩单类资源中尚未处理过的 PNG，并把结果写回压缩状态。
// 文件按数量均分给多个 goroutine 并行处理，每个线程的进度单独上报。
func compressTable(ctx context.Context, db *sql.DB, root string, src compressSource, progress func(string, int, int, []workerProgress)) (compressSummary, error) {
	type item struct{ key, path string }
	var list []item
	// 旧版 done/skip 各重试一次，保留此前已节省的字节数。
	rows, e := db.Query(`SELECT ` + src.key + `,local_path FROM ` + src.table + ` WHERE local_path<>'' AND opt_status IN ('','done','skip') AND ` + src.where)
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
				savedBytes := int64(0)
				if !valid {
					state = "failed"
				} else if statErr != nil || !info.Mode().IsRegular() {
					state = "missing"
				} else if n, ok, err := optimizePNGFileStatsProgress(abs, func(p int) {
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
				if _, err := db.Exec(`UPDATE `+src.table+` SET opt_status=?,opt_saved=opt_saved+? WHERE `+src.key+`=?`, state, savedBytes, v.key); err != nil {
					fail(err)
					return
				}
				slots[w].completed.Add(1)
				done.Add(1)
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

// runCompression 在后台进程中执行一次批量压缩，并把进度写入共享状态。
func runCompression(ctx context.Context, c config, mu *sync.Mutex, st *status, target string) {
	mu.Lock()
	st.Compressing = true
	st.Phases = nil
	st.CompressTarget = compressLabel(target)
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

	sum, e := compressAssets(ctx, db, c.Root, target, func(phase string, completed, total int, workers []workerProgress) {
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
		if target != "" && src.target != target {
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
