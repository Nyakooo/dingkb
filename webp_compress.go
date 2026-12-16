package main

import (
	"bytes"
	"fmt"
	"image"
	"image/gif"
	_ "image/jpeg"
	_ "image/png"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/deepteams/webp"
)

const (
	compressModeLossless = "lossless"
	compressModeSmart    = "smart"
	compressModeExtreme  = "extreme"

	// 有损压缩至少节省 15% 体积才替换原图。
	lossyMinSaveRatio = 0.15
	// 限制单张待解码压缩图片的最大像素数（2500 万像素），避免超大拼接图撑爆内存。
	maxCompressPixels = 25_000_000
	// 超过 300 万像素的大图串行进入编解码，防止多路同时把编码器池撑大到数 GB。
	largeImagePixelThreshold = 3_000_000
	// 批量压缩期间设置 Go 运行时软内存上限（512 MiB），促使 GC 及时回收并归还系统内存。
	compressMemoryLimitBytes = 512 << 20
)

var largeImageSem = make(chan struct{}, 1)

type imageKind int

const (
	imageKindGraphic imageKind = iota
	imageKindPhoto
)

type imageCompressOutcome struct {
	Data       []byte
	Ext        string // ".webp" 或 ".png"
	SavedBytes int64
	Status     string // "lossless" | "lossy-smart" | "lossy-extreme" | "skip-lossless" | "skip-smart" | "skip-extreme"
	Replaced   bool
	Lossy      bool
	MeanSSIM   float64
	LocalSSIM  float64
}

func normalizeCompressMode(mode string) string {
	switch strings.ToLower(strings.TrimSpace(mode)) {
	case compressModeLossless:
		return compressModeLossless
	case compressModeExtreme:
		return compressModeExtreme
	default:
		return compressModeSmart
	}
}

func validCompressMode(mode string) bool {
	switch strings.ToLower(strings.TrimSpace(mode)) {
	case "", compressModeLossless, compressModeSmart, compressModeExtreme:
		return true
	default:
		return false
	}
}

func compressModeLabel(mode string) string {
	switch normalizeCompressMode(mode) {
	case compressModeLossless:
		return "无损压缩"
	case compressModeExtreme:
		return "极致压缩"
	default:
		return "智能压缩"
	}
}

// isAnimatedImage 判断 GIF 或 WebP 是否包含多帧动画；动图保持原格式不处理。
func isAnimatedImage(data []byte, ext string) bool {
	switch strings.ToLower(ext) {
	case ".gif":
		g, err := gif.DecodeAll(bytes.NewReader(data))
		return err == nil && len(g.Image) > 1
	case ".webp":
		f, err := webp.GetFeatures(bytes.NewReader(data))
		return err == nil && f != nil && f.HasAnimation
	default:
		return false
	}
}

// classifyImage 二分类：区分图文/截图/透明图与连续色调照片。
// 无法明确判定为照片时优先返回 imageKindGraphic，避免文字模糊。
func classifyImage(img image.Image) imageKind {
	b := img.Bounds()
	w, h := b.Dx(), b.Dy()
	if w < 16 || h < 16 {
		return imageKindGraphic
	}

	// 1. 采样检查是否存在有效透明通道。
	stepX := w / 64
	if stepX < 1 {
		stepX = 1
	}
	stepY := h / 64
	if stepY < 1 {
		stepY = 1
	}
	for y := b.Min.Y; y < b.Max.Y; y += stepY {
		for x := b.Min.X; x < b.Max.X; x += stepX {
			_, _, _, a := img.At(x, y).RGBA()
			if a < 0xf800 {
				return imageKindGraphic
			}
		}
	}

	// 2. 抽样 8×8 像素块，统计纯色/少色块与相邻同色像素比例。
	blocksX := w / 8
	blocksY := h / 8
	strideX := blocksX / 24
	if strideX < 1 {
		strideX = 1
	}
	strideY := blocksY / 24
	if strideY < 1 {
		strideY = 1
	}

	var totalBlocks, flatBlocks, richBlocks int
	var totalPairs, equalPairs int
	colors := make(map[uint32]struct{}, 64)

	for by := 0; by < blocksY; by += strideY {
		y0 := b.Min.Y + by*8
		for bx := 0; bx < blocksX; bx += strideX {
			x0 := b.Min.X + bx*8
			clear(colors)
			for dy := 0; dy < 8; dy++ {
				var prev uint32
				for dx := 0; dx < 8; dx++ {
					r, g, bl, _ := img.At(x0+dx, y0+dy).RGBA()
					q := ((r >> 8) << 16) | ((g >> 8) << 8) | (bl >> 8)
					colors[q] = struct{}{}
					if dx > 0 {
						totalPairs++
						if q == prev {
							equalPairs++
						}
					}
					prev = q
				}
			}
			totalBlocks++
			if len(colors) <= 4 {
				flatBlocks++
			} else if len(colors) >= 10 {
				richBlocks++
			}
		}
	}
	if totalBlocks == 0 {
		return imageKindGraphic
	}
	flatRatio := float64(flatBlocks) / float64(totalBlocks)
	richRatio := float64(richBlocks) / float64(totalBlocks)
	equalRatio := float64(equalPairs) / float64(totalPairs)

	// 连续色调照片几乎没有大片纯色块，且 8-bit 相邻像素完全相同的比例明显低于 UI 截图。
	if flatRatio < 0.25 && richRatio >= 0.50 && equalRatio < 0.45 {
		return imageKindPhoto
	}
	return imageKindGraphic
}

// computeSSIM 计算两张同尺寸图像的全局均值 SSIM 和最差 5% 8×8 窗口的局部 SSIM。
func computeSSIM(orig, comp image.Image) (meanSSIM, localSSIM float64) {
	bo, bc := orig.Bounds(), comp.Bounds()
	w, h := bo.Dx(), bo.Dy()
	if w != bc.Dx() || h != bc.Dy() || w < 8 || h < 8 {
		return 0, 0
	}

	const (
		c1 = 6.5025  // (0.01 * 255)^2
		c2 = 58.5225 // (0.03 * 255)^2
	)

	blocksX := w / 8
	blocksY := h / 8
	stride := 1
	// 大图抽样步进，确保单图 SSIM 校验耗时控制在 ~15ms 内同时覆盖全图。
	for (blocksX/stride)*(blocksY/stride) > 2500 {
		stride++
	}

	scores := make([]float64, 0, (blocksX/stride+1)*(blocksY/stride+1))
	luma := func(img image.Image, x, y int) float64 {
		r, g, bl, _ := img.At(x, y).RGBA()
		return (0.299*float64(r>>8) + 0.587*float64(g>>8) + 0.114*float64(bl>>8))
	}

	var sum float64
	for by := 0; by < blocksY; by += stride {
		oy0 := bo.Min.Y + by*8
		cy0 := bc.Min.Y + by*8
		for bx := 0; bx < blocksX; bx += stride {
			ox0 := bo.Min.X + bx*8
			cx0 := bc.Min.X + bx*8
			var sx, sy, sxx, syy, sxy float64
			for dy := 0; dy < 8; dy++ {
				for dx := 0; dx < 8; dx++ {
					xVal := luma(orig, ox0+dx, oy0+dy)
					yVal := luma(comp, cx0+dx, cy0+dy)
					sx += xVal
					sy += yVal
					sxx += xVal * xVal
					syy += yVal * yVal
					sxy += xVal * yVal
				}
			}
			const n = 64.0
			ux := sx / n
			uy := sy / n
			vx := sxx/n - ux*ux
			vy := syy/n - uy*uy
			vxy := sxy/n - ux*uy
			if vx < 0 {
				vx = 0
			}
			if vy < 0 {
				vy = 0
			}
			num := (2*ux*uy + c1) * (2*vxy + c2)
			den := (ux*ux + uy*uy + c1) * (vx + vy + c2)
			s := 1.0
			if den > 0 {
				s = num / den
			}
			if s > 1 {
				s = 1
			}
			if s < 0 {
				s = 0
			}
			scores = append(scores, s)
			sum += s
		}
	}
	if len(scores) == 0 {
		return 1, 1
	}
	meanSSIM = sum / float64(len(scores))
	sort.Float64s(scores)
	worstN := len(scores) / 20
	if worstN < 1 {
		worstN = 1
	}
	var worstSum float64
	for i := 0; i < worstN; i++ {
		worstSum += scores[i]
	}
	localSSIM = worstSum / float64(worstN)
	return meanSSIM, localSSIM
}

type lossyTarget struct {
	qualities    []float32
	minMeanSSIM  float64
	minLocalSSIM float64
}

func selectLossyTarget(target, mode string) (lossyTarget, bool) {
	switch mode {
	case compressModeLossless:
		return lossyTarget{}, false
	case compressModeExtreme:
		switch target {
		case "thumbnails":
			return lossyTarget{qualities: []float32{72, 82}, minMeanSSIM: 0.960, minLocalSSIM: 0.86}, true
		case "avatars":
			return lossyTarget{qualities: []float32{78, 86}, minMeanSSIM: 0.970, minLocalSSIM: 0.88}, true
		default:
			return lossyTarget{qualities: []float32{80, 88, 94}, minMeanSSIM: 0.975, minLocalSSIM: 0.91}, true
		}
	default: // smart
		switch target {
		case "thumbnails":
			return lossyTarget{qualities: []float32{80, 88}, minMeanSSIM: 0.975, minLocalSSIM: 0.90}, true
		case "avatars":
			return lossyTarget{qualities: []float32{85, 92}, minMeanSSIM: 0.980, minLocalSSIM: 0.92}, true
		default:
			return lossyTarget{qualities: []float32{90, 95}, minMeanSSIM: 0.985, minLocalSSIM: 0.94}, true
		}
	}
}

func encodeWebP(img image.Image, lossless bool, quality float32) ([]byte, error) {
	var buf bytes.Buffer
	method := 3
	if lossless {
		// VP8L 下 Quality=75、Method=1 仍是 100% 比特级无损，但比 Quality=100、Method=4 快约 2 倍且显著降低内存占用。
		quality = 75
		method = 1
	}
	opts := &webp.Options{Lossless: lossless, Quality: quality, Method: method}
	if err := webp.Encode(&buf, img, opts); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func losslessStatusForMode(mode string) string {
	switch normalizeCompressMode(mode) {
	case compressModeSmart:
		return "lossless-smart"
	case compressModeExtreme:
		return "lossless-extreme"
	default:
		return "lossless"
	}
}

// compressImageBytes 按资源类别和模式执行统一图片压缩（PNG/JPEG/WebP），内置内容识别与 SSIM 质量门禁。
func compressImageBytes(input []byte, ext, target, mode string, progress func(int)) (imageCompressOutcome, error) {
	mode = normalizeCompressMode(mode)
	ext = strings.ToLower(ext)
	skipStatus := "skip-" + mode
	p := func(v int) {
		if progress != nil {
			progress(v)
		}
	}
	p(5)
	if len(input) == 0 || len(input) > maxPNGBytes {
		p(100)
		return imageCompressOutcome{Status: skipStatus}, nil
	}
	if isAnimatedImage(input, ext) {
		p(100)
		return imageCompressOutcome{Status: skipStatus}, nil
	}
	// 已经是有损 WebP 的文件不再重复有损编码，避免代际劣化。
	if ext == ".webp" {
		if f, err := webp.GetFeatures(bytes.NewReader(input)); err == nil && f != nil && f.Format == "lossy" {
			p(100)
			return imageCompressOutcome{Status: skipStatus}, nil
		}
	}

	// 先读文件头检查尺寸，超过 WebP 尺寸上限或 2500 万像素直接跳过，不把整张超大图解码进内存。
	cfg, _, cfgErr := image.DecodeConfig(bytes.NewReader(input))
	if cfgErr == nil {
		pixels := int64(cfg.Width) * int64(cfg.Height)
		if cfg.Width <= 0 || cfg.Height <= 0 || cfg.Width > webp.MaxDimension || cfg.Height > webp.MaxDimension || pixels > maxCompressPixels {
			p(100)
			return imageCompressOutcome{Status: skipStatus}, nil
		}
		if pixels > largeImagePixelThreshold {
			largeImageSem <- struct{}{}
			defer func() { <-largeImageSem }()
		}
	}

	img, _, err := image.Decode(bytes.NewReader(input))
	if err != nil {
		return imageCompressOutcome{}, fmt.Errorf("解码图片失败: %w", err)
	}
	p(25)

	origSize := int64(len(input))

	// 决定是否尝试有损路径：仅在非无损模式下，对缩略图/头像或判定为照片的原图启用有损。
	useLossy := false
	lt, allowLossy := selectLossyTarget(target, mode)
	if allowLossy {
		if target == "thumbnails" || target == "avatars" {
			useLossy = true
		} else if classifyImage(img) == imageKindPhoto {
			useLossy = true
		}
	}
	p(35)

	if useLossy {
		maxAllowed := int64(float64(origSize) * (1.0 - lossyMinSaveRatio))
		for idx, q := range lt.qualities {
			base := 35 + idx*45/len(lt.qualities)
			mid := 35 + (idx*2+1)*45/(len(lt.qualities)*2)
			end := 35 + (idx+1)*45/len(lt.qualities)
			p(base)
			out, err := encodeWebP(img, false, q)
			if err != nil {
				continue
			}
			p(mid)
			if int64(len(out)) > maxAllowed {
				p(end)
				continue
			}
			decoded, err := webp.Decode(bytes.NewReader(out))
			if err != nil {
				p(end)
				continue
			}
			meanS, localS := computeSSIM(img, decoded)
			p(end)
			if meanS >= lt.minMeanSSIM && localS >= lt.minLocalSSIM {
				p(100)
				return imageCompressOutcome{
					Data:       out,
					Ext:        ".webp",
					SavedBytes: origSize - int64(len(out)),
					Status:     "lossy-" + mode,
					Replaced:   true,
					Lossy:      true,
					MeanSSIM:   meanS,
					LocalSSIM:  localS,
				}, nil
			}
		}
		// 有损质量或收益不达标，回退到无损尝试。
	}

	// 无损路径：优先尝试快速 WebP 无损；仅当 PNG 未被 WebP 明显缩小（<5%）时再回退 PNG 无损重压，避免每张图重复双编码。
	var bestData []byte
	bestExt := ""
	bestSize := origSize

	// JPEG 转 WebP 无损通常会变大；本身已是无损 WebP 的图形也无需重复 VP8L 重编码。
	if ext != ".jpg" && ext != ".jpeg" && ext != ".webp" {
		p(55)
		if webpOut, err := encodeWebP(img, true, 75); err == nil && int64(len(webpOut)) < bestSize {
			bestData = webpOut
			bestExt = ".webp"
			bestSize = int64(len(webpOut))
		}
	}

	if ext == ".png" && (bestData == nil || float64(origSize-bestSize) < float64(origSize)*0.05) {
		p(72)
		if pngOut, ok := optimizePNGBytesProgress(input, func(sub int) {
			p(72 + sub*25/100)
		}); ok && int64(len(pngOut)) < bestSize {
			bestData = pngOut
			bestExt = ".png"
			bestSize = int64(len(pngOut))
		}
	}
	p(100)

	if bestData != nil && bestSize < origSize {
		return imageCompressOutcome{
			Data:       bestData,
			Ext:        bestExt,
			SavedBytes: origSize - bestSize,
			Status:     losslessStatusForMode(mode),
			Replaced:   true,
			Lossy:      false,
		}, nil
	}
	return imageCompressOutcome{Status: skipStatus}, nil
}

// replaceImageFileAtomically 把压缩后的字节原子写入目标路径（扩展名变更时写入新路径并由调用方在 DB 提交后删旧文件）。
func replaceImageFileAtomically(origAbs, newExt string, data []byte) (newAbs string, changedPath bool, err error) {
	origExt := filepath.Ext(origAbs)
	if strings.EqualFold(origExt, newExt) {
		if err = atomicWrite(origAbs, data); err != nil {
			return "", false, err
		}
		return origAbs, false, nil
	}
	stem := strings.TrimSuffix(origAbs, origExt)
	newAbs = stem + newExt
	if err = atomicWrite(newAbs, data); err != nil {
		return "", false, err
	}
	return newAbs, true, nil
}

// cleanupStalePath 在数据库事务成功提交新路径后安全删除旧文件。
func cleanupStalePath(oldAbs, newAbs string) {
	if oldAbs != "" && newAbs != "" && oldAbs != newAbs {
		_ = os.Remove(oldAbs)
	}
}
