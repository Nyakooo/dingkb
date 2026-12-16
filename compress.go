package main

import (
	"bytes"
	"compress/zlib"
	"encoding/binary"
	"hash/crc32"
	"io"
	"os"
	"path/filepath"
	"sync"
)

const (
	maxPNGBytes    = 32 << 20
	maxInflatedPNG = 256 << 20
	// 自适应滤波需要额外分配像素与滤波缓冲，限制其输入规模以免同步线程长时间占用。
	maxAdaptivePNG = 64 << 20
)

var pngSignature = []byte{137, 80, 78, 71, 13, 10, 26, 10}

// 旧标记仅在成功替换文件时更新。
var oldPNGMarker = []byte("DingKB\x00optimized")
var pngOptimizeMarker = []byte("DingKB\x00optimized-v2")

// hasPNGOptimizeMarker 快速扫描 PNG 块，判断文件是否已由本程序压缩过。
func hasPNGOptimizeMarker(input []byte) bool {
	if len(input) < 8 || !bytes.Equal(input[:8], pngSignature) {
		return false
	}
	for offset := 8; offset+12 <= len(input); {
		n := int64(binary.BigEndian.Uint32(input[offset:]))
		if n < 0 || int64(offset)+12+n > int64(len(input)) {
			return false
		}
		kind := string(input[offset+4 : offset+8])
		if kind == "tEXt" && bytes.Equal(input[offset+8:offset+8+int(n)], pngOptimizeMarker) {
			return true
		}
		offset += 12 + int(n)
		if kind == "IEND" {
			break
		}
	}
	return false
}

func writePNGChunk(out *bytes.Buffer, kind string, data []byte) {
	start := out.Len()
	var buf [4]byte
	binary.BigEndian.PutUint32(buf[:], uint32(len(data)))
	out.Write(buf[:])
	out.WriteString(kind)
	out.Write(data)
	binary.BigEndian.PutUint32(buf[:], crc32.ChecksumIEEE(out.Bytes()[start+4:]))
	out.Write(buf[:])
}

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

func optimizePNGBytes(input []byte) ([]byte, bool) {
	return optimizePNGBytesProgress(input, nil)
}

// optimizePNGBytesProgress 与 optimizePNGBytes 相同，额外按阶段上报 0-100 的进度。
func optimizePNGBytesProgress(input []byte, progress func(int)) ([]byte, bool) {
	p := func(v int) {
		if progress != nil {
			progress(v)
		}
	}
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
	original, ok := inflatePNG(idat.Bytes(), layout.height*(layout.rowBytes+1))
	if !ok {
		return nil, false
	}
	p(15)

	raw := original
	var palette, alpha []byte
	var pixels []byte
	if layout.interlace == 0 && len(original) <= maxAdaptivePNG {
		pixels, ok = unfilterPNG(original, layout)
		if !ok {
			return nil, false
		}
		if canChangePNGColor(chunks) && layout.bitDepth == 8 && (layout.colorType == 2 || layout.colorType == 6) {
			packed, pal, trns, bits := indexedPNG(pixels, layout)
			if packed != nil {
				raw, palette, alpha = packed, pal, trns
				ihdr = bytes.Clone(ihdr)
				ihdr[8], ihdr[9] = bits, 3
			} else if layout.colorType == 6 && opaquePNG(pixels) {
				ihdr = bytes.Clone(ihdr)
				ihdr[9] = 2
				raw = stripPNGAlpha(original, layout.rowBytes, 1)
				pixels = stripPNGAlpha(pixels, layout.rowBytes, 0)
				layout.bpp = 3
				layout.rowBytes = 3 * layout.width
			}
		}
		if palette == nil && needsPNGFilter(raw, layout) {
			raw = filterPNGAdaptive(pixels, layout, func(q int) { p(15 + q*15/100) })
		}
	}
	p(30)
	best, ok := deflatePNGProgress(raw, func(q int) { p(30 + q*35/100) })
	if !ok {
		return nil, false
	}
	// 整图使用 Sub 能让相邻行的重复字节更容易被 DEFLATE 发现。
	if pixels != nil && palette == nil && layout.colorType != 3 && filterPNGSub(raw, pixels, layout) {
		if alt, ok := deflatePNGProgress(raw, func(q int) { p(65 + q*30/100) }); ok && len(alt) < len(best) {
			best = alt
		}
	}
	if len(best) >= len(input) {
		p(100)
		return nil, false
	}
	var out bytes.Buffer
	out.Grow(len(best) + 128)
	out.Write(pngSignature)
	inserted := false
	for _, c := range chunks {
		switch c.kind {
		case "IHDR":
			writePNGChunk(&out, "IHDR", ihdr)
		case "IDAT":
			if inserted {
				continue
			}
			if palette != nil {
				writePNGChunk(&out, "PLTE", palette)
			}
			if len(alpha) > 0 {
				writePNGChunk(&out, "tRNS", alpha)
			}
			writePNGChunk(&out, "IDAT", best)
			inserted = true
		case "IEND":
			writePNGChunk(&out, "tEXt", pngOptimizeMarker)
			out.Write(c.raw)
		default:
			if c.kind == "tEXt" && (bytes.Equal(c.raw[8:len(c.raw)-4], oldPNGMarker) || bytes.Equal(c.raw[8:len(c.raw)-4], pngOptimizeMarker)) {
				continue
			}
			out.Write(c.raw)
		}
	}
	if out.Len() >= len(input) {
		p(100)
		return nil, false
	}
	p(100)
	return out.Bytes(), true
}

// optimizePNGFileStats 在无损压缩成功时返回节省的字节数与是否发生替换。
func optimizePNGFileStats(path string) (int64, bool, error) {
	return optimizePNGFileStatsProgress(path, nil)
}

// optimizePNGFileStatsProgress 与 optimizePNGFileStats 相同，额外按阶段上报 0-100 的进度。
func optimizePNGFileStatsProgress(path string, progress func(int)) (int64, bool, error) {
	p := func(v int) {
		if progress != nil {
			progress(v)
		}
	}
	p(5)
	f, e := os.Open(path)
	if e != nil {
		return 0, false, e
	}
	data, e := io.ReadAll(io.LimitReader(f, maxPNGBytes+1))
	f.Close()
	if e != nil {
		return 0, false, e
	}
	if len(data) > maxPNGBytes {
		p(100)
		return 0, false, nil
	}
	// 已优化过的文件直接跳过，避免重复做无意义的解压与压缩。
	if hasPNGOptimizeMarker(data) {
		p(100)
		return 0, false, nil
	}
	out, ok := optimizePNGBytesProgress(data, progress)
	if !ok {
		return 0, false, nil
	}
	tmp, e := os.CreateTemp(filepath.Dir(path), ".optimize-*")
	if e != nil {
		return 0, false, e
	}
	name := tmp.Name()
	defer os.Remove(name)
	if _, e = tmp.Write(out); e != nil {
		tmp.Close()
		return 0, false, e
	}
	if e = tmp.Sync(); e != nil {
		tmp.Close()
		return 0, false, e
	}
	if e = tmp.Close(); e != nil {
		return 0, false, e
	}
	if e = os.Rename(name, path); e != nil {
		return 0, false, e
	}
	p(100)
	return int64(len(data) - len(out)), true, nil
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

func inflatePNG(data []byte, expected int) ([]byte, bool) {
	src := bytes.NewReader(data)
	r, e := zlib.NewReader(src)
	if e != nil {
		return nil, false
	}
	var out bytes.Buffer
	out.Grow(min(expected, len(data)*4, 4<<20))
	n, err := io.Copy(&out, io.LimitReader(r, int64(expected)+1))
	closeErr := r.Close()
	if err != nil || n != int64(expected) || closeErr != nil || src.Len() != 0 {
		return nil, false
	}
	return out.Bytes(), true
}

var pngWriters = sync.Pool{New: func() any {
	w, _ := zlib.NewWriterLevel(io.Discard, 7)
	return w
}}

func deflatePNGProgress(data []byte, progress func(int)) ([]byte, bool) {
	var out bytes.Buffer
	w := pngWriters.Get().(*zlib.Writer)
	w.Reset(&out)
	defer func() { w.Reset(io.Discard); pngWriters.Put(w) }()
	const chunk = 64 << 10
	for off := 0; off < len(data); {
		end := off + chunk
		if end > len(data) {
			end = len(data)
		}
		if _, e := w.Write(data[off:end]); e != nil {
			w.Close()
			return nil, false
		}
		off = end
		if progress != nil {
			progress(int(int64(off) * 100 / int64(len(data))))
		}
	}
	if e := w.Close(); e != nil {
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
// progress 按已处理行数上报 0-100 的进度（每 64 行采样一次）。
func filterPNGAdaptive(pix []byte, l pngLayout, progress func(int)) []byte {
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
		if progress != nil && (y&63) == 0 {
			progress(int(int64(y+1) * 100 / int64(l.height)))
		}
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

// tRNS、sBIT、bKGD 等块的含义依赖颜色类型，遇到这些块时只压缩像素流。
func canChangePNGColor(chunks []pngChunk) bool {
	for _, c := range chunks {
		switch c.kind {
		case "IHDR", "IDAT", "IEND", "tEXt", "zTXt", "iTXt", "gAMA", "cHRM", "sRGB", "iCCP", "pHYs", "tIME", "eXIf":
		default:
			return false
		}
	}
	return true
}

func opaquePNG(pixels []byte) bool {
	for i := 3; i < len(pixels); i += 4 {
		if pixels[i] != 255 {
			return false
		}
	}
	return true
}

// PNG 各通道独立预测。跳过每行的滤波标记后，可直接去掉完全不透明的 alpha 通道。
func stripPNGAlpha(data []byte, rowBytes, prefix int) []byte {
	j := 0
	for i := 0; i < len(data); i += rowBytes + prefix {
		if prefix != 0 {
			data[j] = data[i]
			j++
		}
		for k := i + prefix; k < i+prefix+rowBytes; k += 4 {
			copy(data[j:j+3], data[k:k+3])
			j += 3
		}
	}
	return data[:j]
}

func needsPNGFilter(data []byte, l pngLayout) bool {
	for i := 0; i < len(data); i += l.rowBytes + 1 {
		if data[i] != 0 {
			return false
		}
	}
	return l.colorType != 3
}

func filterPNGSub(data, pixels []byte, l pngLayout) bool {
	changed := false
	for y := 0; y < l.height; y++ {
		row := data[y*(l.rowBytes+1) : (y+1)*(l.rowBytes+1)]
		if row[0] == 1 {
			continue
		}
		changed = true
		row[0] = 1
		src := pixels[y*l.rowBytes : (y+1)*l.rowBytes]
		dst := row[1:]
		copy(dst, src[:l.bpp])
		for i := l.bpp; i < len(src); i++ {
			dst[i] = src[i] - src[i-l.bpp]
		}
	}
	return changed
}
