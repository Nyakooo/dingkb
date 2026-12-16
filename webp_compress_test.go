package main

import (
	"bytes"
	"context"
	"image"
	"image/color"
	"image/gif"
	"image/jpeg"
	"image/png"
	"math"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func makeTestScreenshot(w, h int) *image.RGBA {
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	bg := color.RGBA{245, 247, 250, 255}
	card := color.RGBA{255, 255, 255, 255}
	border := color.RGBA{218, 224, 234, 255}
	ink := color.RGBA{30, 38, 52, 255}
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			c := bg
			if x >= 24 && x < w-24 && y >= 24 && y < h-24 {
				c = card
				if (y-24)%28 == 0 || (x-24)%120 == 0 {
					c = border
				} else if (y-24)%28 >= 8 && (y-24)%28 <= 18 && (x%9 < 3 && y%3 == 0) {
					c = ink
				}
			}
			img.SetRGBA(x, y, c)
		}
	}
	return img
}

func makeTestPhoto(w, h int) *image.RGBA {
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	clamp := func(v float64) uint8 {
		if v < 0 {
			return 0
		}
		if v > 255 {
			return 255
		}
		return uint8(v)
	}
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			fx, fy := float64(x)/float64(w), float64(y)/float64(h)
			r := 128 + 70*math.Sin(fx*5.2+fy*2.1) + 25*math.Cos(fx*19.0)*math.Sin(fy*17.0)
			g := 115 + 65*math.Cos(fy*4.7-fx*1.8) + 20*math.Sin((fx+fy)*23.0)
			b := 135 + 60*math.Sin((fx-fy)*6.1) + 22*math.Cos(fx*29.0-fy*13.0)
			img.SetRGBA(x, y, color.RGBA{clamp(r), clamp(g), clamp(b), 255})
		}
	}
	return img
}

func makeTestAlpha(w, h int) *image.NRGBA {
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			if x > w/4 && x < w*3/4 && y > h/4 && y < h*3/4 {
				img.SetNRGBA(x, y, color.NRGBA{37, 99, 235, 255})
			} else {
				img.SetNRGBA(x, y, color.NRGBA{37, 99, 235, 0})
			}
		}
	}
	return img
}

func TestClassifyImage(t *testing.T) {
	if got := classifyImage(makeTestScreenshot(400, 300)); got != imageKindGraphic {
		t.Fatalf("文字截图应判定为 graphic，实际=%v", got)
	}
	if got := classifyImage(makeTestAlpha(200, 200)); got != imageKindGraphic {
		t.Fatalf("透明图应判定为 graphic，实际=%v", got)
	}
	if got := classifyImage(makeTestPhoto(400, 300)); got != imageKindPhoto {
		t.Fatalf("连续色调照片应判定为 photo，实际=%v", got)
	}
}

func TestComputeSSIMCatchesLocalBlur(t *testing.T) {
	orig := makeTestScreenshot(256, 256)
	meanSame, localSame := computeSSIM(orig, orig)
	if meanSame < 0.9999 || localSame < 0.9999 {
		t.Fatalf("相同图像 SSIM 应为 1.0，实际 mean=%.4f local=%.4f", meanSame, localSame)
	}
	// 仅破坏左上角一个 32x32 区域，验证局部 SSIM 能抓出局部劣化。
	altered := makeTestScreenshot(256, 256)
	for y := 32; y < 64; y++ {
		for x := 32; x < 64; x++ {
			altered.SetRGBA(x, y, color.RGBA{120, 120, 120, 255})
		}
	}
	meanBad, localBad := computeSSIM(orig, altered)
	if meanBad <= localBad || localBad >= 0.90 {
		t.Fatalf("局部劣化未被 localSSIM 捕获: mean=%.4f local=%.4f", meanBad, localBad)
	}
}

func TestCompressImageBytesSmartAndSafety(t *testing.T) {
	// 1. 照片 PNG 在智能模式下应转为高质量有损 WebP 且大幅节省体积。
	var photoPNG bytes.Buffer
	if err := png.Encode(&photoPNG, makeTestPhoto(400, 300)); err != nil {
		t.Fatal(err)
	}
	out, err := compressImageBytes(photoPNG.Bytes(), ".png", "assets", compressModeSmart, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !out.Replaced || !out.Lossy || out.Ext != ".webp" || out.Status != "lossy-smart" {
		t.Fatalf("照片智能压缩结果异常: %+v", out)
	}
	if out.MeanSSIM < 0.985 || out.LocalSSIM < 0.94 {
		t.Fatalf("照片 SSIM 未达标: mean=%.4f local=%.4f", out.MeanSSIM, out.LocalSSIM)
	}

	// 2. 已经是有损 WebP 的文件不再重复编码。
	again, err := compressImageBytes(out.Data, ".webp", "assets", compressModeExtreme, nil)
	if err != nil || again.Replaced {
		t.Fatalf("已有损 WebP 不应重复编码: replaced=%v err=%v", again.Replaced, err)
	}

	// 3. 文字截图在智能模式下必须走无损，不能有损模糊文字。
	var shotPNG bytes.Buffer
	if err := png.Encode(&shotPNG, makeTestScreenshot(400, 300)); err != nil {
		t.Fatal(err)
	}
	shotOut, err := compressImageBytes(shotPNG.Bytes(), ".png", "assets", compressModeSmart, nil)
	if err != nil {
		t.Fatal(err)
	}
	if shotOut.Lossy {
		t.Fatalf("文字截图不应被有损压缩: %+v", shotOut)
	}

	// 4. 动态 GIF 保持原格式跳过。
	var animBuf bytes.Buffer
	pal := color.Palette{color.Black, color.White}
	f1 := image.NewPaletted(image.Rect(0, 0, 16, 16), pal)
	f2 := image.NewPaletted(image.Rect(0, 0, 16, 16), pal)
	if err := gif.EncodeAll(&animBuf, &gif.GIF{Image: []*image.Paletted{f1, f2}, Delay: []int{10, 10}}); err != nil {
		t.Fatal(err)
	}
	gifOut, err := compressImageBytes(animBuf.Bytes(), ".gif", "assets", compressModeSmart, nil)
	if err != nil || gifOut.Replaced {
		t.Fatalf("动图不应被处理: replaced=%v err=%v", gifOut.Replaced, err)
	}
}

func TestCompressAssetsWithModeUpdatesPathAndNoReencode(t *testing.T) {
	rootDir := t.TempDir()
	db, err := openStore(rootDir)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	for _, dir := range []string{"attachments", "thumbnails", "avatars"} {
		if err = os.MkdirAll(filepath.Join(rootDir, dir), 0700); err != nil {
			t.Fatal(err)
		}
	}

	var photoPNG, photoJPG bytes.Buffer
	if err = png.Encode(&photoPNG, makeTestPhoto(360, 240)); err != nil {
		t.Fatal(err)
	}
	if err = jpeg.Encode(&photoJPG, makeTestPhoto(360, 240), &jpeg.Options{Quality: 95}); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(rootDir, "attachments", "p1.png"), photoPNG.Bytes(), 0600); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(rootDir, "attachments", "p2.jpg"), photoJPG.Bytes(), 0600); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(rootDir, "thumbnails", "t1.png"), photoPNG.Bytes(), 0600); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(rootDir, "avatars", "u1.png"), photoPNG.Bytes(), 0600); err != nil {
		t.Fatal(err)
	}

	for _, q := range []string{
		`INSERT INTO conversations(id,name,kind) VALUES('c1','示例群','群聊')`,
		`INSERT INTO messages(key,conversation_id,sender,timestamp,body) VALUES('m1','c1','张三',1,'photo')`,
		`INSERT INTO assets(id,message_key,name,local_path,kind) VALUES('a1','m1','p1.png','attachments/p1.png','image')`,
		`INSERT INTO assets(id,message_key,name,local_path,kind) VALUES('a2','m1','p2.jpg','attachments/p2.jpg','image')`,
		`INSERT INTO thumbnails(asset_id,local_path) VALUES('a1','thumbnails/t1.png')`,
		`INSERT INTO avatars(uid,local_path) VALUES('u1','avatars/u1.png')`,
	} {
		if _, err = db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}

	sum, err := compressAssetsWithMode(context.Background(), db, rootDir, "", compressModeSmart, nil)
	if err != nil {
		t.Fatal(err)
	}
	if sum.Total != 4 || sum.Compressed != 4 || sum.Saved <= 0 {
		t.Fatalf("智能压缩批量统计异常: %+v", sum)
	}

	// 确认旧文件已清理，数据库已切换到 .webp。
	var p1, st1 string
	if err = db.QueryRow(`SELECT local_path,opt_status FROM assets WHERE id='a1'`).Scan(&p1, &st1); err != nil {
		t.Fatal(err)
	}
	if p1 != "attachments/p1.webp" || st1 != "lossy-smart" {
		t.Fatalf("a1 数据库路径或状态异常: path=%q status=%q", p1, st1)
	}
	if _, err = os.Stat(filepath.Join(rootDir, "attachments", "p1.png")); !os.IsNotExist(err) {
		t.Fatal("旧 PNG 文件未被清理")
	}

	// 验证 Web 接口能正确输出转换后的 .webp 头像与附件。
	rootFS, err := os.OpenRoot(rootDir)
	if err != nil {
		t.Fatal(err)
	}
	defer rootFS.Close()
	h := webHandlerWithToken(rootFS, db, "100000001", "tok")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("GET", "http://127.0.0.1:52745/api/avatar?id=u1", nil))
	if rec.Code != 200 || !strings.Contains(rec.Header().Get("Content-Type"), "webp") {
		t.Fatalf("WebP 头像输出异常: code=%d ct=%q", rec.Code, rec.Header().Get("Content-Type"))
	}

	// 切到极致模式时，已做过 lossy-smart 的图片不得重复编码。
	again, err := compressAssetsWithMode(context.Background(), db, rootDir, "", compressModeExtreme, nil)
	if err != nil {
		t.Fatal(err)
	}
	if again.Total != 0 {
		t.Fatalf("已有损图片不应被再次处理: %+v", again)
	}

	// 验证文字截图在 smart 模式下走无损后，再次执行 smart 不得重复扫描（Total 必须为 0）。
	var shotBuf bytes.Buffer
	if err = png.Encode(&shotBuf, makeTestScreenshot(400, 300)); err != nil {
		t.Fatal(err)
	}
	shotPath := filepath.Join(rootDir, "attachments", "s1.png")
	if err = os.WriteFile(shotPath, shotBuf.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err = db.Exec(`INSERT INTO assets(id,message_key,name,local_path,kind) VALUES('s1','m1','s1.png','attachments/s1.png','image')`); err != nil {
		t.Fatal(err)
	}
	firstShot, err := compressAssetsWithMode(context.Background(), db, rootDir, "assets", compressModeSmart, nil)
	if err != nil {
		t.Fatal(err)
	}
	if firstShot.Total != 1 {
		t.Fatalf("首次应处理 1 张截图: %+v", firstShot)
	}
	secondShot, err := compressAssetsWithMode(context.Background(), db, rootDir, "assets", compressModeSmart, nil)
	if err != nil {
		t.Fatal(err)
	}
	if secondShot.Total != 0 {
		t.Fatalf("同模式二次压缩不应重复扫出已无损压缩的截图: %+v", secondShot)
	}
}

func TestSyncPreservesCompressedWebPAvatar(t *testing.T) {
	rootDir := t.TempDir()
	cacheDir := t.TempDir()
	db, err := openStore(rootDir)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	var pngBuf bytes.Buffer
	if err = png.Encode(&pngBuf, makeTestPhoto(128, 128)); err != nil {
		t.Fatal(err)
	}
	src1 := filepath.Join(cacheDir, "avatar_v1.png")
	if err = os.WriteFile(src1, pngBuf.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
	if err = syncAvatarResource(db, rootDir, "u1", src1); err != nil {
		t.Fatal(err)
	}

	var origPath string
	if err = db.QueryRow(`SELECT local_path FROM avatars WHERE uid='u1'`).Scan(&origPath); err != nil {
		t.Fatal(err)
	}
	if !strings.HasSuffix(origPath, ".png") {
		t.Fatalf("首次同步应写入 .png: %q", origPath)
	}

	// 智能压缩将头像替换为 .webp。
	if _, err = compressAssetsWithMode(context.Background(), db, rootDir, "avatars", compressModeSmart, nil); err != nil {
		t.Fatal(err)
	}
	var webpPath, optStatus string
	if err = db.QueryRow(`SELECT local_path, opt_status FROM avatars WHERE uid='u1'`).Scan(&webpPath, &optStatus); err != nil {
		t.Fatal(err)
	}
	if !strings.HasSuffix(webpPath, ".webp") || optStatus != "lossy-smart" {
		t.Fatalf("压缩后应为 .webp 且状态为 lossy-smart: path=%q status=%q", webpPath, optStatus)
	}

	// 再次同步同一源头像：不得拷回旧 .png，也不得清空 opt_status。
	if err = syncAvatarResource(db, rootDir, "u1", src1); err != nil {
		t.Fatal(err)
	}
	var afterPath, afterStatus string
	if err = db.QueryRow(`SELECT local_path, opt_status FROM avatars WHERE uid='u1'`).Scan(&afterPath, &afterStatus); err != nil {
		t.Fatal(err)
	}
	if afterPath != webpPath || afterStatus != "lossy-smart" {
		t.Fatalf("重复同步破坏了已压缩头像: path=%q status=%q", afterPath, afterStatus)
	}
	if _, err = os.Stat(filepath.Join(rootDir, filepath.FromSlash(origPath))); !os.IsNotExist(err) {
		t.Fatalf("重复同步不应重新拷贝旧 .png 文件: %s", origPath)
	}

	// 源头像变更（新文件名）时应正常更新并重置 opt_status。
	src2 := filepath.Join(cacheDir, "avatar_v2.png")
	if err = os.WriteFile(src2, pngBuf.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
	if err = syncAvatarResource(db, rootDir, "u1", src2); err != nil {
		t.Fatal(err)
	}
	var newPath, newStatus string
	if err = db.QueryRow(`SELECT local_path, opt_status FROM avatars WHERE uid='u1'`).Scan(&newPath, &newStatus); err != nil {
		t.Fatal(err)
	}
	if !strings.HasSuffix(newPath, ".png") || newPath == origPath || newStatus != "" {
		t.Fatalf("头像换新后应更新路径并清空 opt_status: path=%q status=%q", newPath, newStatus)
	}
}
