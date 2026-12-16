package main

import (
	"context"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"testing"
)

func TestGenerateThumbnailsConcurrent(t *testing.T) {
	root := t.TempDir()
	db, e := openStore(root)
	if e != nil {
		t.Fatal(e)
	}
	defer db.Close()
	for _, q := range []string{
		`INSERT INTO conversations(id,name,kind) VALUES('c','群','群聊')`,
		`INSERT INTO messages(key,conversation_id,sender,timestamp,body) VALUES('m','c','甲',1,'')`,
	} {
		if _, e = db.Exec(q); e != nil {
			t.Fatal(e)
		}
	}
	dir := filepath.Join(root, "attachments")
	if e = os.MkdirAll(dir, 0700); e != nil {
		t.Fatal(e)
	}
	const total = 6
	for i := 0; i < total; i++ {
		id := fmt.Sprintf("a%d", i)
		im := image.NewRGBA(image.Rect(0, 0, 100+i*20, 80+i*10))
		for y := 0; y < im.Bounds().Dy(); y++ {
			for x := 0; x < im.Bounds().Dx(); x++ {
				im.Set(x, y, color.RGBA{uint8(x), uint8(y), uint8(i * 30), 255})
			}
		}
		f, err := os.Create(filepath.Join(dir, id+".png"))
		if err != nil {
			t.Fatal(err)
		}
		if err = png.Encode(f, im); err != nil {
			f.Close()
			t.Fatal(err)
		}
		f.Close()
		if _, e = db.Exec(`INSERT INTO assets(id,message_key,name,local_path,kind) VALUES(?, 'm', ?, ?, 'image')`, id, id+".png", "attachments/"+id+".png"); e != nil {
			t.Fatal(e)
		}
	}
	if e = generateThumbnails(context.Background(), db, root, nil); e != nil {
		t.Fatal(e)
	}
	var count int
	if e = db.QueryRow(`SELECT COUNT(*) FROM thumbnails`).Scan(&count); e != nil || count != total {
		t.Fatalf("缩略图数量 %d: %v", count, e)
	}
	for i := 0; i < total; i++ {
		p := filepath.Join(root, "thumbnails", fmt.Sprintf("a%d.webp", i))
		f, err := os.Open(p)
		if err != nil {
			t.Fatal(err)
		}
		cfg, format, err := image.DecodeConfig(f)
		f.Close()
		if err != nil || format != "webp" || cfg.Width != 100+i*20 || cfg.Height != 80+i*10 {
			t.Fatalf("缩略图格式或尺寸错误 format=%q %dx%d: %v", format, cfg.Width, cfg.Height, err)
		}
		var st string
		if err = db.QueryRow(`SELECT opt_status FROM thumbnails WHERE asset_id=?`, fmt.Sprintf("a%d", i)).Scan(&st); err != nil || st != "lossy-smart" {
			t.Fatalf("新生成 WebP 缩略图应标记 lossy-smart: st=%q err=%v", st, err)
		}
	}
	// 新生成的 WebP 缩略图在智能压缩下应无需再次处理。
	sum, err := compressAssetsWithMode(context.Background(), db, root, "thumbnails", compressModeSmart, nil)
	if err != nil || sum.Total != 0 {
		t.Fatalf("新生成缩略图不应再被智能压缩重复扫出: sum=%+v err=%v", sum, err)
	}
}

func TestThumbnailResize(t *testing.T) {
	d := t.TempDir()
	src := filepath.Join(d, "in.png")
	f, e := os.Create(src)
	if e != nil {
		t.Fatal(e)
	}
	img := image.NewRGBA(image.Rect(0, 0, 800, 400))
	img.Set(0, 0, color.RGBA{255, 0, 0, 255})
	if e = png.Encode(f, img); e != nil {
		t.Fatal(e)
	}
	f.Close()
	out := filepath.Join(d, "thumbnails", "out.jpg")
	if e = createThumbnail(src, out); e != nil {
		t.Fatal(e)
	}
	f, e = os.Open(out)
	if e != nil {
		t.Fatal(e)
	}
	defer f.Close()
	cfg, _, e := image.DecodeConfig(f)
	if e != nil || cfg.Width != 320 || cfg.Height != 160 {
		t.Fatalf("尺寸错误 %dx%d %v", cfg.Width, cfg.Height, e)
	}
}
