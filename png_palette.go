package main

func pngRGBAKey(p []byte, channels int) uint32 {
	a := byte(255)
	if channels == 4 {
		a = p[3]
	}
	return uint32(p[0])<<24 | uint32(p[1])<<16 | uint32(p[2])<<8 | uint32(a)
}

func indexedPNG(pixels []byte, l pngLayout) (filtered, palette, transparency []byte, depth byte) {
	if l.interlace != 0 || l.bitDepth != 8 || (l.colorType != 2 && l.colorType != 6) || len(pixels) == 0 || len(pixels) != l.height*l.rowBytes {
		return nil, nil, nil, 0
	}
	// 先统计颜色，避免给超出调色板容量的照片分配整幅索引图。
	indices := make(map[uint32]byte, 256)
	var alpha [256]byte
	var previous uint32
	for i := 0; i < len(pixels); i += l.channels {
		key := pngRGBAKey(pixels[i:], l.channels)
		if i != 0 && key == previous {
			continue
		}
		previous = key
		if _, found := indices[key]; found {
			continue
		}
		n := len(indices)
		if n == 256 {
			return nil, nil, nil, 0
		}
		indices[key] = byte(n)
		palette = append(palette, pixels[i:i+3]...)
		alpha[n] = byte(key)
		if alpha[n] != 255 {
			transparency = alpha[:n+1]
		}
	}
	depth = 1
	for len(indices) > 1<<depth {
		depth *= 2
	}
	stride := 1 + (l.width*int(depth)+7)/8
	filtered = make([]byte, stride*l.height)
	var idx byte
	i := 0
	for y := 0; y < l.height; y++ {
		row := filtered[y*stride+1 : (y+1)*stride]
		for x := 0; x < l.width; x++ {
			key := pngRGBAKey(pixels[i:], l.channels)
			if i == 0 || key != previous {
				idx = indices[key]
				previous = key
			}
			bit := x * int(depth)
			row[bit/8] |= idx << (8 - int(depth) - bit%8)
			i += l.channels
		}
	}
	return
}
