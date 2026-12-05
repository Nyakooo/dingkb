package main

import (
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"testing"
)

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
