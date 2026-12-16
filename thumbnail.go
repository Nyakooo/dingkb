package main

import (
	"context"
	"database/sql"
	"image"
	"image/color"
	_ "image/gif"
	_ "image/jpeg"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"

	"github.com/deepteams/webp"
)

func createThumbnail(src, dest string) error {
	f, e := os.Open(src)
	if e != nil {
		return e
	}
	defer f.Close()
	cfg, _, e := image.DecodeConfig(f)
	if e != nil {
		return e
	}
	if cfg.Width <= 0 || cfg.Height <= 0 || int64(cfg.Width)*int64(cfg.Height) > 40_000_000 {
		return os.ErrInvalid
	}
	if _, e = f.Seek(0, 0); e != nil {
		return e
	}
	im, _, e := image.Decode(f)
	if e != nil {
		return e
	}
	w, h := cfg.Width, cfg.Height
	const max = 320
	if w > max || h > max {
		if w > h {
			h = h * max / w
			w = max
		} else {
			w = w * max / h
			h = max
		}
		if w < 1 {
			w = 1
		}
		if h < 1 {
			h = 1
		}
	}
	out := image.NewRGBA(image.Rect(0, 0, w, h))
	bounds := im.Bounds()
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			r, g, b, a := im.At(bounds.Min.X+x*bounds.Dx()/w, bounds.Min.Y+y*bounds.Dy()/h).RGBA()
			out.Set(x, y, color.RGBA{uint8((r + (0xffff - a)) >> 8), uint8((g + (0xffff - a)) >> 8), uint8((b + (0xffff - a)) >> 8), 255})
		}
	}
	if e = os.MkdirAll(filepath.Dir(dest), 0700); e != nil {
		return e
	}
	tmp, e := os.CreateTemp(filepath.Dir(dest), ".thumb-*")
	if e != nil {
		return e
	}
	name := tmp.Name()
	defer os.Remove(name)
	if strings.EqualFold(filepath.Ext(dest), ".webp") {
		if e = webp.Encode(tmp, out, &webp.Options{Lossless: false, Quality: 80, Method: 3}); e != nil {
			tmp.Close()
			return e
		}
	} else {
		encoder := png.Encoder{CompressionLevel: png.BestCompression}
		if e = encoder.Encode(tmp, out); e != nil {
			tmp.Close()
			return e
		}
	}
	if e = tmp.Close(); e != nil {
		return e
	}
	return os.Rename(name, dest)
}
func generateThumbnails(ctx context.Context, db *sql.DB, root string, progress func(string, int, int)) error {
	rows, e := db.Query(`SELECT a.id,a.local_path FROM assets a LEFT JOIN thumbnails t ON t.asset_id=a.id LEFT JOIN messages m ON m.key=a.message_key WHERE a.kind='image' AND a.local_path<>'' AND t.asset_id IS NULL ORDER BY coalesce(m.timestamp,0) DESC, a.rowid DESC LIMIT 100`)
	if e != nil {
		return e
	}
	type pair struct{ id, p string }
	var all []pair
	for rows.Next() {
		var v pair
		if e = rows.Scan(&v.id, &v.p); e != nil {
			rows.Close()
			return e
		}
		all = append(all, v)
	}
	e = rows.Err()
	rows.Close()
	if e != nil {
		return e
	}
	var done atomic.Int64
	if progress != nil {
		progress("生成缩略图", 0, len(all))
	}
	return forEachConcurrent(ctx, len(all), syncWorkers(), func(ctx context.Context, i int) error {
		if progress != nil {
			defer func() { progress("生成缩略图", int(done.Add(1)), len(all)) }()
		}
		v := all[i]
		if err := ctx.Err(); err != nil {
			return err
		}
		rel := filepath.ToSlash(filepath.Join("thumbnails", v.id+".webp"))
		if err := createThumbnail(filepath.Join(root, filepath.FromSlash(v.p)), filepath.Join(root, filepath.FromSlash(rel))); err != nil {
			return nil
		}
		if _, err := db.Exec(`INSERT OR REPLACE INTO thumbnails(asset_id,local_path,opt_status) VALUES(?,?,'lossy-smart')`, v.id, rel); err != nil {
			return err
		}
		return nil
	})
}
