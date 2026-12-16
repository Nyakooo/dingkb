package main

import (
	"bytes"
	"compress/zlib"
	"encoding/binary"
	"image/color"
	"image/png"
	"testing"
)

func TestIndexedPNGExactColors(t *testing.T) {
	for _, tc := range []struct {
		colors int
		depth  byte
	}{{1, 1}, {2, 1}, {3, 2}, {4, 2}, {5, 4}, {16, 4}, {17, 8}, {256, 8}, {257, 0}} {
		for _, ct := range []byte{2, 6} {
			header := make([]byte, 13)
			width := tc.colors | 1
			binary.BigEndian.PutUint32(header, uint32(width))
			binary.BigEndian.PutUint32(header[4:], 2)
			header[8], header[9] = 8, ct
			l, ok := parsePNGLayout(header)
			if !ok {
				t.Fatal("invalid input layout")
			}
			var pixels []byte
			for i := 0; i < width*2; i++ {
				k := i % tc.colors
				pixels = append(pixels, byte(k), byte(k>>8), 42)
				if ct == 6 {
					pixels = append(pixels, 255)
					if k < 2 {
						pixels[len(pixels)-1] = 0
					}
				}
			}
			raw, pal, alpha, depth := indexedPNG(pixels, l)
			if depth != tc.depth {
				t.Fatalf("%d colors: depth %d", tc.colors, depth)
			}
			if tc.depth == 0 {
				if raw != nil || pal != nil || alpha != nil {
					t.Fatal("accepted 257 colors")
				}
				continue
			}
			if len(pal) != 3*tc.colors || (ct == 2 && alpha != nil) || (ct == 6 && len(alpha) != min(2, tc.colors)) {
				t.Fatalf("%d colors: palette=%d alpha=%v", tc.colors, len(pal), alpha)
			}
			header[8], header[9] = depth, 3
			var b bytes.Buffer
			b.WriteString("\x89PNG\r\n\x1a\n")
			b.Write(pngExtra("IHDR", header))
			b.Write(pngExtra("PLTE", pal))
			if len(alpha) > 0 {
				b.Write(pngExtra("tRNS", alpha))
			}
			var data bytes.Buffer
			z := zlib.NewWriter(&data)
			if _, err := z.Write(raw); err != nil {
				t.Fatal(err)
			}
			if err := z.Close(); err != nil {
				t.Fatal(err)
			}
			b.Write(pngExtra("IDAT", data.Bytes()))
			b.Write(pngExtra("IEND", nil))
			img, err := png.Decode(&b)
			if err != nil {
				t.Fatal(err)
			}
			for i := 0; i < width*2; i++ {
				p := pixels[i*l.channels:]
				want := color.NRGBA{p[0], p[1], p[2], 255}
				if ct == 6 {
					want.A = p[3]
				}
				got := color.NRGBAModel.Convert(img.At(i%width, i/width))
				if got != want {
					t.Fatalf("%d colors, pixel %d: got %v want %v", tc.colors, i, got, want)
				}
			}
		}
	}
}

func TestIndexedPNGAlphaDistinguishesColors(t *testing.T) {
	l := pngLayout{width: 3, height: 1, bitDepth: 8, colorType: 6, channels: 4, rowBytes: 12, bpp: 4}
	raw, pal, alpha, depth := indexedPNG([]byte{1, 2, 3, 255, 1, 2, 3, 127, 1, 2, 3, 255}, l)
	if depth != 1 || !bytes.Equal(raw, []byte{0, 0x40}) || len(pal) != 6 || !bytes.Equal(alpha, []byte{255, 127}) {
		t.Fatalf("got %v %v %v %d", raw, pal, alpha, depth)
	}
}
