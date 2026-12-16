package main

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"image"
	"image/color"
	"os"
	"path/filepath"
	"sync"
	"testing"
)

func TestCompressAssetsBatch(t *testing.T) {
	root := t.TempDir()
	db, e := openStore(root)
	if e != nil {
		t.Fatal(e)
	}
	defer db.Close()
	im := image.NewRGBA(image.Rect(0, 0, 64, 64))
	for y := 0; y < 64; y++ {
		for x := 0; x < 64; x++ {
			im.Set(x, y, color.RGBA{uint8(x * 3), uint8(y * 3), uint8(x ^ y), 255})
		}
	}
	if e = os.MkdirAll(filepath.Join(root, "attachments"), 0700); e != nil {
		t.Fatal(e)
	}
	p := filepath.Join(root, "attachments", "a.png")
	if e = os.WriteFile(p, encodePNG(t, im), 0600); e != nil {
		t.Fatal(e)
	}
	before, _ := os.Stat(p)
	for _, dir := range []string{"thumbnails", "avatars"} {
		if e = os.MkdirAll(filepath.Join(root, dir), 0700); e != nil {
			t.Fatal(e)
		}
		if e = os.WriteFile(filepath.Join(root, dir, "x.png"), encodePNG(t, im), 0600); e != nil {
			t.Fatal(e)
		}
	}
	for _, q := range []string{
		`INSERT INTO conversations(id,name,kind) VALUES('c','g','群聊')`,
		`INSERT INTO messages(key,conversation_id,sender,timestamp,body) VALUES('m','c','x',1,'hi')`,
		`INSERT INTO assets(id,message_key,name,local_path,kind) VALUES('a','m','a.png','attachments/a.png','image')`,
		`INSERT INTO thumbnails(asset_id,local_path) VALUES('a','thumbnails/x.png')`,
		`INSERT INTO avatars(uid,local_path) VALUES('u','avatars/x.png')`,
	} {
		if _, e = db.Exec(q); e != nil {
			t.Fatal(e)
		}
	}
	sum, e := compressAssets(context.Background(), db, root, "", nil)
	if e != nil {
		t.Fatal(e)
	}
	if sum.Total != 3 || sum.Compressed != 3 || sum.Saved <= 0 {
		t.Fatalf("压缩统计错误: %+v", sum)
	}
	after, _ := os.Stat(p)
	if after.Size() >= before.Size() {
		t.Fatal("压缩后文件未变小")
	}
	var state string
	var saved int64
	if e = db.QueryRow(`SELECT opt_status,opt_saved FROM assets WHERE id='a'`).Scan(&state, &saved); e != nil {
		t.Fatal(e)
	}
	if state != "done-v2" || saved <= 0 {
		t.Fatalf("压缩状态未写入: %s %d", state, saved)
	}
	for _, q := range []string{
		`SELECT opt_status FROM thumbnails WHERE asset_id='a'`,
		`SELECT opt_status FROM avatars WHERE uid='u'`,
	} {
		var opt string
		if e = db.QueryRow(q).Scan(&opt); e != nil {
			t.Fatal(e)
		}
		if opt != "done-v2" {
			t.Fatalf("压缩状态未写入: %s", opt)
		}
	}
	again, e := compressAssets(context.Background(), db, root, "", nil)
	if e != nil {
		t.Fatal(e)
	}
	if again.Total != 0 {
		t.Fatalf("已完成资源不应重复处理: %+v", again)
	}

	for _, q := range []string{
		`UPDATE assets SET opt_status=''`,
		`UPDATE thumbnails SET opt_status=''`,
		`UPDATE avatars SET opt_status=''`,
	} {
		if _, e = db.Exec(q); e != nil {
			t.Fatal(e)
		}
	}
	only, e := compressAssets(context.Background(), db, root, "avatars", nil)
	if e != nil {
		t.Fatal(e)
	}
	if only.Total != 1 {
		t.Fatalf("按类别压缩应只处理头像: %+v", only)
	}
	var assetState, thumbState string
	if e = db.QueryRow(`SELECT opt_status FROM assets WHERE id='a'`).Scan(&assetState); e != nil {
		t.Fatal(e)
	}
	if e = db.QueryRow(`SELECT opt_status FROM thumbnails WHERE asset_id='a'`).Scan(&thumbState); e != nil {
		t.Fatal(e)
	}
	if assetState != "" || thumbState != "" {
		t.Fatalf("未选中的类别不应被处理: assets=%q thumbnails=%q", assetState, thumbState)
	}
}

func TestScanDiskUsage(t *testing.T) {
	root := t.TempDir()
	files := map[string]int{"attachments/a.png": 10, "thumbnails/t.png": 5, "avatars/v.png": 3, "dingkb.db": 7}
	for name, size := range files {
		p := filepath.Join(root, filepath.FromSlash(name))
		if e := os.MkdirAll(filepath.Dir(p), 0700); e != nil {
			t.Fatal(e)
		}
		if e := os.WriteFile(p, make([]byte, size), 0600); e != nil {
			t.Fatal(e)
		}
	}
	v := scanDiskUsage(root)
	if v.Assets != 10 || v.Thumbnails != 5 || v.Avatars != 3 || v.Database != 7 || v.Total != 25 {
		t.Fatalf("磁盘统计错误: %+v", v)
	}
	if v.AssetCount != 1 || v.ThumbnailCount != 1 || v.AvatarCount != 1 {
		t.Fatalf("文件计数错误: %+v", v)
	}
}

func TestCompressWorkersBounds(t *testing.T) {
	if n := compressWorkers(); n < 1 || n > maxCompressWorkers {
		t.Fatalf("压缩并发数越界: %d", n)
	}
}

// prepareCompressAssets 创建 count 个可压缩 PNG 资源并写入 assets 表。
func prepareCompressAssets(t *testing.T, root string, count int) *sql.DB {
	t.Helper()
	db, e := openStore(root)
	if e != nil {
		t.Fatal(e)
	}
	im := image.NewRGBA(image.Rect(0, 0, 48, 48))
	for y := 0; y < 48; y++ {
		for x := 0; x < 48; x++ {
			im.Set(x, y, color.RGBA{uint8(x * 5), uint8(y * 5), uint8(x ^ y), 255})
		}
	}
	data := encodePNG(t, im)
	if e = os.MkdirAll(filepath.Join(root, "attachments"), 0700); e != nil {
		t.Fatal(e)
	}
	for _, q := range []string{
		`INSERT INTO conversations(id,name,kind) VALUES('c','g','群聊')`,
		`INSERT INTO messages(key,conversation_id,sender,timestamp,body) VALUES('m','c','x',1,'hi')`,
	} {
		if _, e = db.Exec(q); e != nil {
			t.Fatal(e)
		}
	}
	for i := 0; i < count; i++ {
		id := fmt.Sprintf("a%d", i)
		rel := fmt.Sprintf("attachments/%s.png", id)
		if e = os.WriteFile(filepath.Join(root, filepath.FromSlash(rel)), data, 0600); e != nil {
			t.Fatal(e)
		}
		if _, e = db.Exec(`INSERT INTO assets(id,message_key,name,local_path,kind) VALUES(?,?,?,?, 'image')`, id, "m", id+".png", rel); e != nil {
			t.Fatal(e)
		}
	}
	return db
}

// TestCompressProgressPerWorker 校验多线程压缩会按线程上报各自的进度条。
func TestCompressProgressPerWorker(t *testing.T) {
	root := t.TempDir()
	db := prepareCompressAssets(t, root, 12)
	defer db.Close()

	type snapshot struct {
		completed int
		workers   []workerProgress
	}
	var mu sync.Mutex
	var snaps []snapshot
	sum, e := compressAssets(context.Background(), db, root, "assets", func(_ string, completed, _ int, workers []workerProgress) {
		mu.Lock()
		snaps = append(snaps, snapshot{completed: completed, workers: append([]workerProgress(nil), workers...)})
		mu.Unlock()
	})
	if e != nil {
		t.Fatal(e)
	}
	if sum.Total != 12 || sum.Compressed != 12 || sum.Saved <= 0 {
		t.Fatalf("压缩统计错误: %+v", sum)
	}

	mu.Lock()
	defer mu.Unlock()
	if len(snaps) == 0 {
		t.Fatal("未上报压缩进度")
	}
	want := compressWorkers()
	if want > 12 {
		want = 12
	}
	first := snaps[0]
	if len(first.workers) != want {
		t.Fatalf("线程进度条数量应为 %d，实际 %d", want, len(first.workers))
	}
	if first.completed != 0 {
		t.Fatalf("首个进度应从 0 开始: %+v", first)
	}
	for i, w := range first.workers {
		if w.Completed != 0 || w.Percent != 0 {
			t.Fatalf("线程 %d 初始进度应为 0: %+v", i+1, w)
		}
	}

	// 并发上报的写入顺序不保证与采样顺序一致，取每个线程的最大完成数校验。
	best := make([]int, want)
	seenPercent := false
	for _, s := range snaps {
		if len(s.workers) != want {
			t.Fatalf("进度条数量不应变化: %d", len(s.workers))
		}
		for i, w := range s.workers {
			if w.Percent < 0 || w.Percent > 100 {
				t.Fatalf("线程 %d 进度越界: %d", i+1, w.Percent)
			}
			if w.Percent > 0 {
				seenPercent = true
			}
			if w.Completed > best[i] {
				best[i] = w.Completed
			}
		}
	}
	if !seenPercent {
		t.Fatal("未上报当前文件的百分比进度")
	}
	doneSum := 0
	for _, n := range best {
		doneSum += n
	}
	if doneSum != 12 {
		t.Fatalf("线程完成数之和应为 12，实际 %d", doneSum)
	}
}

// TestCompressResumeAfterCancel 校验停止后未处理的资源会在下一次压缩中继续处理。
func TestCompressResumeAfterCancel(t *testing.T) {
	root := t.TempDir()
	db := prepareCompressAssets(t, root, 40)
	defer db.Close()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var once sync.Once
	_, e := compressAssets(ctx, db, root, "assets", func(_ string, completed, _ int, _ []workerProgress) {
		if completed >= 3 {
			once.Do(cancel)
		}
	})
	if !errors.Is(e, context.Canceled) {
		t.Fatalf("取消后应返回 context.Canceled，实际 %v", e)
	}
	var remaining int
	if e = db.QueryRow(`SELECT count(*) FROM assets WHERE opt_status=''`).Scan(&remaining); e != nil {
		t.Fatal(e)
	}
	if remaining == 0 {
		t.Fatal("取消后应保留未处理的资源")
	}
	sum, e := compressAssets(context.Background(), db, root, "assets", nil)
	if e != nil {
		t.Fatal(e)
	}
	if sum.Total != remaining {
		t.Fatalf("续压缩应从剩余 %d 张开始，实际 %d", remaining, sum.Total)
	}
	if e = db.QueryRow(`SELECT count(*) FROM assets WHERE opt_status=''`).Scan(&remaining); e != nil {
		t.Fatal(e)
	}
	if remaining != 0 {
		t.Fatalf("续压缩后仍有 %d 张未处理", remaining)
	}
}

// TestCompressCanceled 校验压缩中途取消会停止剩余任务并返回取消错误。
func TestCompressCanceled(t *testing.T) {
	root := t.TempDir()
	db := prepareCompressAssets(t, root, 24)
	defer db.Close()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var once sync.Once
	sum, e := compressAssets(ctx, db, root, "assets", func(_ string, completed, _ int, _ []workerProgress) {
		if completed > 0 {
			once.Do(cancel)
		}
	})
	if !errors.Is(e, context.Canceled) {
		t.Fatalf("取消后应返回 context.Canceled，实际 %v", e)
	}
	if sum.Total != 24 {
		t.Fatalf("压缩总数错误: %+v", sum)
	}
}

func TestCompressRevisitsLegacyOnce(t *testing.T) {
	root := t.TempDir()
	db, err := openStore(root)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	img := image.NewNRGBA(image.Rect(0, 0, 128, 128))
	src := insertBeforeIEND(t, encodePNG(t, img), pngExtra("tEXt", oldPNGMarker))
	for _, state := range []string{"done", "skip"} {
		name := state + ".png"
		if err := os.WriteFile(filepath.Join(root, name), src, 0600); err != nil {
			t.Fatal(err)
		}
		if _, err := db.Exec("INSERT INTO avatars(uid,local_path,opt_status,opt_saved) VALUES(?,?,?,123)", state, name, state); err != nil {
			t.Fatal(err)
		}
	}
	sum, err := compressAssets(t.Context(), db, root, "avatars", nil)
	if err != nil || sum.Compressed != 2 {
		t.Fatalf("legacy: %+v %v", sum, err)
	}
	var saved int64
	if err := db.QueryRow("SELECT sum(opt_saved) FROM avatars").Scan(&saved); err != nil || saved != 246+sum.Saved {
		t.Fatalf("saved=%d, %v", saved, err)
	}
	again, err := compressAssets(t.Context(), db, root, "avatars", nil)
	if err != nil || again.Total != 0 {
		t.Fatalf("repeat: %+v %v", again, err)
	}
}
