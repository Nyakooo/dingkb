package main

import (
	"bytes"
	"compress/zlib"
	"encoding/binary"
	"hash/crc32"
	"io"
	"os"
	"path/filepath"
)

const (
	maxPNGBytes    = 32 << 20
	maxInflatedPNG = 256 << 20
	// 自适应滤波需要额外分配像素与滤波缓冲，限制其输入规模以免同步线程长时间占用。
	maxAdaptivePNG = 64 << 20
)

var pngSignature = []byte{137, 80, 78, 71, 13, 10, 26, 10}

var pngKnownChunks = map[string]bool{
	"IHDR": true, "PLTE": true, "IDAT": true, "IEND": true,
	"tEXt": true, "zTXt": true, "iTXt": true,
	"gAMA": true, "cHRM": true, "sRGB": true, "iCCP": true, "sBIT": true,
	"tRNS": true, "pHYs": true, "bKGD": true, "hIST": true,
	"tIME": true, "eXIf": true, "sPLT": true, "sTER": true,
}

type pngChunk struct {
	kind string
	raw  []byte
}

type pngLayout struct {
	width, height int
	bitDepth      int
	colorType     int
	interlace     int
	channels      int
	rowBytes      int
	bpp           int
}

// Recompresses PNG's IDAT stream without changing any uncompressed bytes or
// ancillary chunks. Animated PNG and malformed files are left untouched.
func optimizePNGBytes(input []byte) ([]byte, bool) {
	if len(input) < 8 || len(input) > maxPNGBytes || !bytes.Equal(input[:8], pngSignature) {
		return nil, false
	}
	var chunks []pngChunk
	var idat bytes.Buffer
	var ihdr []byte
	offset := 8
	seenIDAT, endedIDAT, seenEnd := false, false, false
	for offset < len(input) {
		if len(input)-offset < 12 {
			return nil, false
		}
		n := int64(binary.BigEndian.Uint32(input[offset:]))
		if n < 0 || n > int64(len(input)-offset-12) {
			return nil, false
		}
		end := offset + 12 + int(n)
		raw := input[offset:end]
		kind := string(raw[4:8])
		if crc32.ChecksumIEEE(raw[4:len(raw)-4]) != binary.BigEndian.Uint32(raw[len(raw)-4:]) {
			return nil, false
		}
		if kind == "acTL" || kind == "fcTL" || kind == "fdAT" || kind == "dSIG" {
			return nil, false
		}
		if !pngKnownChunks[kind] && (raw[4]&0x20 == 0 || raw[7]&0x20 == 0) {
			return nil, false
		}
		if kind == "IHDR" {
			if ihdr != nil || len(chunks) != 0 {
				return nil, false
			}
			ihdr = raw[8 : len(raw)-4]
		}
		if kind == "IDAT" {
			if endedIDAT {
				return nil, false
			}
			seenIDAT = true
			idat.Write(raw[8 : len(raw)-4])
		} else if seenIDAT {
			endedIDAT = true
		}
		chunks = append(chunks, pngChunk{kind, raw})
		offset = end
		if kind == "IEND" {
			seenEnd = true
			break
		}
	}
	if !seenIDAT || !seenEnd || offset != len(input) || ihdr == nil {
		return nil, false
	}
	layout, ok := parsePNGLayout(ihdr)
	if !ok {
		return nil, false
	}
	original, ok := inflatePNG(idat.Bytes())
	if !ok || len(original) != layout.height*(layout.rowBytes+1) {
		return nil, false
	}

	var best []byte
	consider := func(raw []byte) {
		c, ok := deflatePNG(raw)
		if ok && (best == nil || len(c) < len(best)) {
			best = c
		}
	}
	consider(original)
	if layout.interlace == 0 && len(original) <= maxAdaptivePNG {
		if pixels, ok := unfilterPNG(original, layout); ok {
			consider(filterPNGAdaptive(pixels, layout))
		}
	}
	if best == nil {
		return nil, false
	}

	var out bytes.Buffer
	out.Write(pngSignature)
	inserted := false
	for _, c := range chunks {
		if c.kind != "IDAT" {
			out.Write(c.raw)
			continue
		}
		if inserted {
			continue
		}
		inserted = true
		var head [8]byte
		binary.BigEndian.PutUint32(head[:4], uint32(len(best)))
		copy(head[4:], "IDAT")
		out.Write(head[:])
		out.Write(best)
		sum := crc32.NewIEEE()
		sum.Write(head[4:])
		sum.Write(best)
		var crc [4]byte
		binary.BigEndian.PutUint32(crc[:], sum.Sum32())
		out.Write(crc[:])
	}
	if out.Len() >= len(input) {
		return nil, false
	}
	return out.Bytes(), true
}

func optimizePNGFile(path string) error {
	f, e := os.Open(path)
	if e != nil {
		return e
	}
	data, e := io.ReadAll(io.LimitReader(f, maxPNGBytes+1))
	f.Close()
	if e != nil {
		return e
	}
	if len(data) > maxPNGBytes {
		return nil
	}
	out, ok := optimizePNGBytes(data)
	if !ok {
		return nil
	}
	tmp, e := os.CreateTemp(filepath.Dir(path), ".optimize-*")
	if e != nil {
		return e
	}
	name := tmp.Name()
	defer os.Remove(name)
	if _, e = tmp.Write(out); e != nil {
		tmp.Close()
		return e
	}
	if e = tmp.Sync(); e != nil {
		tmp.Close()
		return e
	}
	if e = tmp.Close(); e != nil {
		return e
	}
	if e = os.Rename(name, path); e != nil {
		return e
	}
	return nil
}

func parsePNGLayout(ihdr []byte) (pngLayout, bool) {
	if len(ihdr) != 13 {
		return pngLayout{}, false
	}
	var l pngLayout
	l.width = int(binary.BigEndian.Uint32(ihdr[0:4]))
	l.height = int(binary.BigEndian.Uint32(ihdr[4:8]))
	l.bitDepth = int(ihdr[8])
	l.colorType = int(ihdr[9])
	if ihdr[10] != 0 || ihdr[11] != 0 || ihdr[12] > 1 {
		return pngLayout{}, false
	}
	l.interlace = int(ihdr[12])
	switch l.colorType {
	case 0:
		l.channels = 1
		if l.bitDepth != 1 && l.bitDepth != 2 && l.bitDepth != 4 && l.bitDepth != 8 && l.bitDepth != 16 {
			return pngLayout{}, false
		}
	case 2:
		l.channels = 3
		if l.bitDepth != 8 && l.bitDepth != 16 {
			return pngLayout{}, false
		}
	case 3:
		l.channels = 1
		if l.bitDepth != 1 && l.bitDepth != 2 && l.bitDepth != 4 && l.bitDepth != 8 {
			return pngLayout{}, false
		}
	case 4:
		l.channels = 2
		if l.bitDepth != 8 && l.bitDepth != 16 {
			return pngLayout{}, false
		}
	case 6:
		l.channels = 4
		if l.bitDepth != 8 && l.bitDepth != 16 {
			return pngLayout{}, false
		}
	default:
		return pngLayout{}, false
	}
	if l.width <= 0 || l.height <= 0 {
		return pngLayout{}, false
	}
	bits := int64(l.channels) * int64(l.bitDepth)
	rowBits := int64(l.width) * bits
	if rowBits <= 0 || rowBits > int64(maxInflatedPNG)*8 {
		return pngLayout{}, false
	}
	l.rowBytes = int((rowBits + 7) / 8)
	l.bpp = int((bits + 7) / 8)
	if l.bpp < 1 {
		l.bpp = 1
	}
	if int64(l.height)*int64(l.rowBytes+1) > maxInflatedPNG {
		return pngLayout{}, false
	}
	return l, true
}

func inflatePNG(data []byte) ([]byte, bool) {
	src := bytes.NewReader(data)
	r, e := zlib.NewReader(src)
	if e != nil {
		return nil, false
	}
	var out bytes.Buffer
	n, e := io.Copy(&out, io.LimitReader(r, maxInflatedPNG+1))
	closeErr := r.Close()
	if e != nil || closeErr != nil || n > maxInflatedPNG || src.Len() != 0 {
		return nil, false
	}
	return out.Bytes(), true
}

func deflatePNG(data []byte) ([]byte, bool) {
	var out bytes.Buffer
	w, e := zlib.NewWriterLevel(&out, zlib.BestCompression)
	if e != nil {
		return nil, false
	}
	if _, e = w.Write(data); e != nil {
		w.Close()
		return nil, false
	}
	if e = w.Close(); e != nil {
		return nil, false
	}
	return out.Bytes(), true
}

// unfilterPNG removes the per-row filter bytes, returning raw pixel bytes.
func unfilterPNG(filtered []byte, l pngLayout) ([]byte, bool) {
	stride := l.rowBytes
	if len(filtered) != l.height*(stride+1) {
		return nil, false
	}
	pix := make([]byte, l.height*stride)
	for y := 0; y < l.height; y++ {
		row := filtered[y*(stride+1) : (y+1)*(stride+1)]
		dst := pix[y*stride : (y+1)*stride]
		var prior []byte
		if y > 0 {
			prior = pix[(y-1)*stride : y*stride]
		}
		switch row[0] {
		case 0:
			copy(dst, row[1:])
		case 1:
			for i := 0; i < stride; i++ {
				var left byte
				if i >= l.bpp {
					left = dst[i-l.bpp]
				}
				dst[i] = row[1+i] + left
			}
		case 2:
			for i := 0; i < stride; i++ {
				var up byte
				if prior != nil {
					up = prior[i]
				}
				dst[i] = row[1+i] + up
			}
		case 3:
			for i := 0; i < stride; i++ {
				var left, up int
				if i >= l.bpp {
					left = int(dst[i-l.bpp])
				}
				if prior != nil {
					up = int(prior[i])
				}
				dst[i] = row[1+i] + byte((left+up)/2)
			}
		case 4:
			for i := 0; i < stride; i++ {
				var a, b, c byte
				if i >= l.bpp {
					a = dst[i-l.bpp]
				}
				if prior != nil {
					b = prior[i]
					if i >= l.bpp {
						c = prior[i-l.bpp]
					}
				}
				dst[i] = row[1+i] + paeth(a, b, c)
			}
		default:
			return nil, false
		}
	}
	return pix, true
}

// filterPNGAdaptive picks the filter with the smallest sum of absolute
// signed differences for each row, which usually compresses better.
func filterPNGAdaptive(pix []byte, l pngLayout) []byte {
	stride := l.rowBytes
	out := make([]byte, l.height*(stride+1))
	cand := make([]byte, stride)
	bestRow := make([]byte, stride)
	for y := 0; y < l.height; y++ {
		raw := pix[y*stride : (y+1)*stride]
		var prior []byte
		if y > 0 {
			prior = pix[(y-1)*stride : y*stride]
		}
		bestScore := int64(1) << 62
		bestType := byte(0)
		for ft := byte(0); ft < 5; ft++ {
			filterPNGRow(ft, raw, prior, l.bpp, cand)
			var score int64
			for _, v := range cand {
				if v >= 128 {
					score += int64(256 - int(v))
				} else {
					score += int64(v)
				}
			}
			if score < bestScore {
				bestScore = score
				bestType = ft
				copy(bestRow, cand)
			}
		}
		out[y*(stride+1)] = bestType
		copy(out[y*(stride+1)+1:], bestRow)
	}
	return out
}

func filterPNGRow(ft byte, raw, prior []byte, bpp int, dst []byte) {
	for i := 0; i < len(raw); i++ {
		var a, b, c byte
		if i >= bpp {
			a = raw[i-bpp]
		}
		if prior != nil {
			b = prior[i]
			if i >= bpp {
				c = prior[i-bpp]
			}
		}
		switch ft {
		case 0:
			dst[i] = raw[i]
		case 1:
			dst[i] = raw[i] - a
		case 2:
			dst[i] = raw[i] - b
		case 3:
			dst[i] = raw[i] - byte((int(a)+int(b))/2)
		case 4:
			dst[i] = raw[i] - paeth(a, b, c)
		}
	}
}

func paeth(a, b, c byte) byte {
	p := int(a) + int(b) - int(c)
	pa := absInt(p - int(a))
	pb := absInt(p - int(b))
	pc := absInt(p - int(c))
	if pa <= pb && pa <= pc {
		return a
	}
	if pb <= pc {
		return b
	}
	return c
}

func absInt(v int) int {
	if v < 0 {
		return -v
	}
	return v
}
