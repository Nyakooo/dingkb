package main

import (
	"bytes"
	"compress/zlib"
	"encoding/binary"
	"hash/crc32"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"testing"
)

func pngExtra(kind string, data []byte) []byte {
	var out bytes.Buffer
	var h [8]byte
	binary.BigEndian.PutUint32(h[:4], uint32(len(data)))
	copy(h[4:], kind)
	out.Write(h[:])
	out.Write(data)
	c := crc32.NewIEEE()
	c.Write(h[4:])
	c.Write(data)
	var x [4]byte
	binary.BigEndian.PutUint32(x[:], c.Sum32())
	out.Write(x[:])
	return out.Bytes()
}

func insertBeforeIEND(t *testing.T, in, chunk []byte) []byte {
	t.Helper()
	if len(in) < 12 || string(in[len(in)-8:len(in)-4]) != "IEND" {
		t.Fatal("缺少 IEND")
	}
	out := append([]byte{}, in[:len(in)-12]...)
	out = append(out, chunk...)
	return append(out, in[len(in)-12:]...)
}

func splitIDAT(t *testing.T, in []byte, parts int) []byte {
	t.Helper()
	var payload []byte
	for offset := 8; offset < len(in); {
		n := int(binary.BigEndian.Uint32(in[offset:]))
		end := offset + 12 + n
		if string(in[offset+4:offset+8]) == "IDAT" {
			payload = append(payload, in[offset+8:offset+8+n]...)
		}
		offset = end
	}
	if len(payload) == 0 {
		t.Fatal("没有 IDAT")
	}
	var out bytes.Buffer
	out.Write(in[:8])
	offset := 8
	split := false
	for offset < len(in) {
		n := int(binary.BigEndian.Uint32(in[offset:]))
		end := offset + 12 + n
		kind := string(in[offset+4 : offset+8])
		if kind == "IDAT" {
			if !split {
				split = true
				step := (len(payload) + parts - 1) / parts
				for i := 0; i < len(payload); i += step {
					j := i + step
					if j > len(payload) {
						j = len(payload)
					}
					out.Write(pngExtra("IDAT", payload[i:j]))
				}
			}
		} else {
			out.Write(in[offset:end])
		}
		offset = end
	}
	return out.Bytes()
}

func corruptIHDR(t *testing.T, in []byte, mutate func([]byte)) []byte {
	t.Helper()
	if len(in) < 33 || string(in[12:16]) != "IHDR" {
		t.Fatal("缺少 IHDR")
	}
	out := append([]byte{}, in...)
	mutate(out[16:29])
	binary.BigEndian.PutUint32(out[29:33], crc32.ChecksumIEEE(out[12:29]))
	return out
}

func encodePNG(t *testing.T, im image.Image) []byte {
	t.Helper()
	var buf bytes.Buffer
	enc := png.Encoder{CompressionLevel: png.NoCompression}
	if e := enc.Encode(&buf, im); e != nil {
		t.Fatal(e)
	}
	return buf.Bytes()
}

func assertSamePixels(t *testing.T, before, after []byte) {
	t.Helper()
	a, e := png.Decode(bytes.NewReader(before))
	if e != nil {
		t.Fatal(e)
	}
	b, e := png.Decode(bytes.NewReader(after))
	if e != nil {
		t.Fatal(e)
	}
	if a.Bounds() != b.Bounds() {
		t.Fatalf("尺寸变化 %v != %v", a.Bounds(), b.Bounds())
	}
	for y := a.Bounds().Min.Y; y < a.Bounds().Max.Y; y++ {
		for x := a.Bounds().Min.X; x < a.Bounds().Max.X; x++ {
			r1, g1, b1, a1 := a.At(x, y).RGBA()
			r2, g2, b2, a2 := b.At(x, y).RGBA()
			if r1 != r2 || g1 != g2 || b1 != b2 || a1 != a2 {
				t.Fatalf("像素变化 (%d,%d)", x, y)
			}
		}
	}
}

func testImages() []struct {
	name string
	im   image.Image
} {
	gray := image.NewGray(image.Rect(0, 0, 97, 53))
	gray16 := image.NewGray16(image.Rect(0, 0, 61, 41))
	rgba := image.NewNRGBA(image.Rect(0, 0, 83, 47))
	rgba16 := image.NewNRGBA64(image.Rect(0, 0, 39, 29))
	palette := image.NewPaletted(image.Rect(0, 0, 71, 37), color.Palette{
		color.RGBA{0, 0, 0, 255}, color.RGBA{255, 0, 0, 255},
		color.RGBA{0, 255, 0, 255}, color.RGBA{0, 0, 255, 255},
		color.RGBA{255, 255, 0, 255}, color.RGBA{0, 255, 255, 255},
		color.RGBA{255, 0, 255, 255}, color.RGBA{255, 255, 255, 255},
	})
	for y := 0; y < 53; y++ {
		for x := 0; x < 97; x++ {
			gray.SetGray(x, y, color.Gray{uint8(x*3 + y)})
		}
	}
	for y := 0; y < 41; y++ {
		for x := 0; x < 61; x++ {
			gray16.SetGray16(x, y, color.Gray16{uint16(x*701 + y*13)})
		}
	}
	for y := 0; y < 47; y++ {
		for x := 0; x < 83; x++ {
			rgba.Set(x, y, color.NRGBA{uint8(x * 2), uint8(y * 3), uint8(x + y), uint8(255 - x)})
		}
	}
	for y := 0; y < 29; y++ {
		for x := 0; x < 39; x++ {
			rgba16.Set(x, y, color.NRGBA64{uint16(x * 1200), uint16(y * 1900), 3000, uint16(65535 - x*700)})
		}
	}
	for y := 0; y < 37; y++ {
		for x := 0; x < 71; x++ {
			palette.SetColorIndex(x, y, uint8((x+y)%len(palette.Palette)))
		}
	}
	return []struct {
		name string
		im   image.Image
	}{
		{"gray8", gray}, {"gray16", gray16}, {"rgba8", rgba},
		{"rgba16", rgba16}, {"palette", palette},
	}
}

func TestOptimizeMarkerSkipsRepeat(t *testing.T) {
	im := image.NewNRGBA(image.Rect(0, 0, 120, 80))
	for y := 0; y < 80; y++ {
		for x := 0; x < 120; x++ {
			im.SetNRGBA(x, y, color.NRGBA{uint8(x * 2), uint8(y * 3), uint8(x + y), 255})
		}
	}
	path := filepath.Join(t.TempDir(), "a.png")
	if e := os.WriteFile(path, encodePNG(t, im), 0600); e != nil {
		t.Fatal(e)
	}
	if _, ok, e := optimizePNGFileStats(path); e != nil || !ok {
		t.Fatalf("首次压缩应产生收益: ok=%v err=%v", ok, e)
	}
	data, e := os.ReadFile(path)
	if e != nil {
		t.Fatal(e)
	}
	if !hasPNGOptimizeMarker(data) {
		t.Fatal("压缩后应写入已优化标记")
	}
	if _, ok, e := optimizePNGFileStats(path); e != nil || ok {
		t.Fatalf("重复压缩应快速跳过: ok=%v err=%v", ok, e)
	}
}

func TestOptimizePNGPreservesPixelsAndMetadata(t *testing.T) {
	im := image.NewNRGBA(image.Rect(0, 0, 180, 120))
	for y := 0; y < 120; y++ {
		for x := 0; x < 180; x++ {
			im.Set(x, y, color.NRGBA{uint8(x), uint8(y), 50, 128})
		}
	}
	b := encodePNG(t, im)
	metadata := pngExtra("tEXt", []byte("Comment\x00hello"))
	withMeta := insertBeforeIEND(t, b, metadata)
	out, ok := optimizePNGBytes(withMeta)
	if !ok || len(out) >= len(withMeta) {
		t.Fatal("未降低体积")
	}
	if !bytes.Contains(out, metadata) {
		t.Fatal("元数据被修改")
	}
	assertSamePixels(t, withMeta, out)
	if _, ok = optimizePNGBytes(out); ok {
		t.Fatal("无收益时不应替换")
	}
}

func TestOptimizePNGAdaptiveAcrossColorTypes(t *testing.T) {
	for _, c := range testImages() {
		t.Run(c.name, func(t *testing.T) {
			src := encodePNG(t, c.im)
			out, ok := optimizePNGBytes(src)
			if !ok || len(out) >= len(src) {
				t.Fatalf("未降低体积: %d -> %d", len(src), len(out))
			}
			assertSamePixels(t, src, out)
		})
	}
}

func TestOptimizePNGMultipleIDAT(t *testing.T) {
	im := image.NewNRGBA(image.Rect(0, 0, 150, 90))
	for y := 0; y < 90; y++ {
		for x := 0; x < 150; x++ {
			im.Set(x, y, color.NRGBA{uint8(x * 5), uint8(y * 7), uint8(x ^ y), 255})
		}
	}
	src := splitIDAT(t, encodePNG(t, im), 3)
	if _, e := png.Decode(bytes.NewReader(src)); e != nil {
		t.Fatal(e)
	}
	out, ok := optimizePNGBytes(src)
	if !ok || len(out) >= len(src) {
		t.Fatal("多 IDAT 未降低体积")
	}
	assertSamePixels(t, src, out)
}

func TestOptimizePNGRejectsUnsafeInput(t *testing.T) {
	base := encodePNG(t, image.NewGray(image.Rect(0, 0, 40, 30)))
	cases := map[string][]byte{
		"非 PNG":   []byte("not a png at all"),
		"尾部多余数据":  append(append([]byte{}, base...), 'x'),
		"未知关键块":   insertBeforeIEND(t, base, pngExtra("WHAT", []byte{1})),
		"动画块":     insertBeforeIEND(t, base, pngExtra("acTL", make([]byte, 8))),
		"非法 IHDR": corruptIHDR(t, base, func(d []byte) { d[12] = 2 }),
		"截断":      base[:len(base)/2],
	}
	for name, in := range cases {
		t.Run(name, func(t *testing.T) {
			if _, ok := optimizePNGBytes(in); ok {
				t.Fatal("不应处理")
			}
		})
	}
}

func TestOptimizePNGColorReduction(t *testing.T) {
	const width, height = 129, 64
	for _, tc := range []struct {
		name             string
		opaque, metadata bool
		wantType         byte
	}{
		{"transparent_palette", false, false, 3}, {"opaque_rgba", true, false, 2}, {"significant_bits", true, true, 6},
	} {
		t.Run(tc.name, func(t *testing.T) {
			hdr := make([]byte, 13)
			binary.BigEndian.PutUint32(hdr, width)
			binary.BigEndian.PutUint32(hdr[4:], height)
			hdr[8], hdr[9] = 8, 6
			var data bytes.Buffer
			z, err := zlib.NewWriterLevel(&data, zlib.NoCompression)
			if err != nil {
				t.Fatal(err)
			}
			var prior []byte
			for y := 0; y < height; y++ {
				row := make([]byte, width*4)
				for x := 0; x < width; x++ {
					if tc.opaque {
						copy(row[x*4:], []byte{byte(x), byte(y), 100, 255})
					} else {
						copy(row[x*4:], []byte{byte(x % 3), byte(y % 2), 72, byte(x % 3 * 127)})
					}
				}
				filtered := make([]byte, 1+len(row))
				filtered[0] = byte(y % 5)
				filterPNGRow(filtered[0], row, prior, 4, filtered[1:])
				if _, err := z.Write(filtered); err != nil {
					t.Fatal(err)
				}
				prior = row
			}
			if err := z.Close(); err != nil {
				t.Fatal(err)
			}
			src := append(bytes.Clone(pngSignature), pngExtra("IHDR", hdr)...)
			metadata := pngExtra("sBIT", []byte{8, 8, 8, 8})
			if tc.metadata {
				src = append(src, metadata...)
			}
			src = append(src, pngExtra("IDAT", data.Bytes())...)
			src = append(src, pngExtra("tEXt", oldPNGMarker)...)
			src = append(src, pngExtra("IEND", nil)...)
			out, ok := optimizePNGBytes(src)
			if !ok || out[25] != tc.wantType || !hasPNGOptimizeMarker(out) || bytes.Contains(out, pngExtra("tEXt", oldPNGMarker)) {
				t.Fatal("unexpected color type or marker")
			}
			if tc.metadata && !bytes.Contains(out, metadata) {
				t.Fatal("lost sBIT")
			}
			assertSamePixels(t, src, out)
		})
	}
}

func BenchmarkOptimizePNG(b *testing.B) {
	im := image.NewNRGBA(image.Rect(0, 0, 1280, 720))
	for y := 0; y < 720; y++ {
		for x := 0; x < 1280; x++ {
			c := color.NRGBA{241, 244, 249, 255}
			if x < 260 {
				c = color.NRGBA{41, 54, 83, 255}
			}
			if y%48 < 34 && x > 300 && x < 1000 {
				c = color.NRGBA{255, 255, 255, 255}
				if y%48 > 10 && y%48 < 24 && x > 318 && x < 318+(y/48*179)%610 && (x*19+y*13+x*y)%11 < 4 {
					c = color.NRGBA{31, 45, 51, 255}
				}
			}
			im.SetNRGBA(x, y, c)
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, im); err != nil {
		b.Fatal(err)
	}
	b.ReportAllocs()
	b.ResetTimer()
	var saved int
	for range b.N {
		out, ok := optimizePNGBytes(buf.Bytes())
		if !ok {
			b.Fatal("no savings")
		}
		saved = buf.Len() - len(out)
	}
	b.ReportMetric(float64(saved), "saved-B/op")
}
