package logo

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"image"
	"image/color"
	_ "image/gif"
	_ "image/jpeg"
	"image/png"
	"math"
	"sort"
	"strconv"
	"strings"
)

// DetectImageFormat inspects magic bytes and returns a normalized format name:
// "png", "jpeg", "gif", "ico", "webp", "svg", or "".
func DetectImageFormat(data []byte) string {
	if len(data) >= 8 && bytes.Equal(data[:8], []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n'}) {
		return "png"
	}
	if len(data) >= 3 && data[0] == 0xff && data[1] == 0xd8 && data[2] == 0xff {
		return "jpeg"
	}
	if len(data) >= 6 && (bytes.Equal(data[:6], []byte("GIF87a")) || bytes.Equal(data[:6], []byte("GIF89a"))) {
		return "gif"
	}
	if len(data) >= 4 && data[0] == 0x00 && data[1] == 0x00 && data[2] == 0x01 && data[3] == 0x00 {
		return "ico"
	}
	if len(data) >= 12 && bytes.Equal(data[:4], []byte("RIFF")) && bytes.Equal(data[8:12], []byte("WEBP")) {
		return "webp"
	}
	head := bytes.TrimSpace(data)
	if len(head) > 512 {
		head = head[:512]
	}
	lower := strings.ToLower(string(head))
	if strings.HasPrefix(lower, "<svg") || (strings.HasPrefix(lower, "<?xml") && strings.Contains(lower, "<svg")) {
		return "svg"
	}
	return ""
}

// Process converts raw image bytes (PNG, JPEG, GIF, ICO) into a firmware-compatible PNG
// honoring opts and enforcing the 256 KiB LittleFS file size ceiling.
func Process(raw []byte, opts Options) (ProcessResult, error) {
	opts = opts.Normalize()
	if err := opts.Validate(); err != nil {
		return ProcessResult{}, err
	}
	if len(raw) == 0 {
		return ProcessResult{}, fmt.Errorf("%w: üres képfájl", ErrUnsupportedFormat)
	}

	srcImg, srcFormat, err := decodeImage(raw)
	if err != nil {
		return ProcessResult{}, err
	}
	srcBounds := srcImg.Bounds()
	srcW, srcH := srcBounds.Dx(), srcBounds.Dy()
	if srcW <= 0 || srcH <= 0 {
		return ProcessResult{}, fmt.Errorf("%w: érvénytelen képméret", ErrUnsupportedFormat)
	}
	if srcW < MinSourceDimension || srcH < MinSourceDimension {
		return ProcessResult{}, fmt.Errorf("%w: a forráskép túl kicsi (%dx%d px, minimum %dx%d px)", ErrUnsupportedFormat, srcW, srcH, MinSourceDimension, MinSourceDimension)
	}

	nrgba := toNRGBA(srcImg)
	if err := validateNonBlankImage(nrgba); err != nil {
		return ProcessResult{}, err
	}
	bg, hasBG := parseHexColor(opts.Background)

	// Convert according to requested options, then enforce MaxLogoFileBytes fallback if needed.
	attempt := func(curOpts Options) (ProcessResult, error) {
		resized := resizeImage(nrgba, curOpts.Size, curOpts.Fit, bg, hasBG)
		encoded, paletteCount, err := encodePNG(resized, curOpts, bg, hasBG)
		if err != nil {
			return ProcessResult{}, err
		}
		b := resized.Bounds()
		return ProcessResult{
			Data:          encoded,
			Width:         b.Dx(),
			Height:        b.Dy(),
			ColorMode:     curOpts.ColorMode,
			Quality:       curOpts.Quality,
			PaletteColors: paletteCount,
			SizeBytes:     len(encoded),
			SourceFormat:  srcFormat,
			SourceWidth:   srcW,
			SourceHeight:  srcH,
		}, nil
	}

	res, err := attempt(opts)
	if err != nil {
		return ProcessResult{}, err
	}
	if len(res.Data) <= MaxLogoFileBytes {
		return res, nil
	}

	// Automatically fall back to more compact color depths if the encoded PNG exceeds 256 KiB.
	fallbackModes := []ColorMode{ColorPalette256, ColorPalette128, ColorPalette64, ColorPalette16}
	for _, mode := range fallbackModes {
		if mode == opts.ColorMode {
			continue
		}
		fb := opts
		fb.ColorMode = mode
		cand, err := attempt(fb)
		if err != nil {
			continue
		}
		if len(cand.Data) <= MaxLogoFileBytes {
			cand.Adjusted = true
			cand.Warning = fmt.Sprintf(
				"A fájl meghaladta a 256 KiB firmware limitet (%s módban %d bájt), automatikusan %s módra tömörítve (%d bájt).",
				opts.ColorMode, res.SizeBytes, mode, cand.SizeBytes,
			)
			return cand, nil
		}
	}

	// Final fallback: step down resolution while using 64-color palette.
	for _, dim := range []int{136, 96, 80, 64} {
		if dim >= opts.Size {
			continue
		}
		fb := opts
		fb.Size = dim
		fb.ColorMode = ColorPalette64
		cand, err := attempt(fb)
		if err != nil {
			continue
		}
		if len(cand.Data) <= MaxLogoFileBytes {
			cand.Adjusted = true
			cand.Warning = fmt.Sprintf(
				"A fájl meghaladta a 256 KiB limitet, automatikusan %dx%d / %s módra csökkentve (%d bájt).",
				dim, dim, fb.ColorMode, cand.SizeBytes,
			)
			return cand, nil
		}
	}

	return ProcessResult{}, fmt.Errorf("%w: a feldolgozott PNG (%d bájt) meghaladja a 256 KiB firmware limitet", ErrImageTooLarge, res.SizeBytes)
}

func validateNonBlankImage(img *image.NRGBA) error {
	b := img.Bounds()
	w, h := b.Dx(), b.Dy()
	if w <= 0 || h <= 0 {
		return fmt.Errorf("%w: érvénytelen képméret", ErrUnsupportedFormat)
	}
	hasVisible := false
	hasTransparent := false
	hasVariation := false
	var first color.NRGBA
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			c := img.NRGBAAt(x, y)
			if c.A == 0 {
				hasTransparent = true
				continue
			}
			if !hasVisible {
				hasVisible = true
				first = c
				continue
			}
			if c != first {
				hasVariation = true
				break
			}
		}
		if hasVariation {
			break
		}
	}
	if !hasVisible {
		return fmt.Errorf("%w: üres, teljesen átlátszó kép", ErrUnsupportedFormat)
	}
	if !hasTransparent && !hasVariation {
		return fmt.Errorf("%w: üres, egyszínű placeholder kép", ErrUnsupportedFormat)
	}
	return nil
}

func decodeImage(raw []byte) (image.Image, string, error) {
	format := DetectImageFormat(raw)
	switch format {
	case "webp":
		return nil, format, fmt.Errorf("%w: a WebP formátumot a Go backend közvetlenül nem dekódolja (helyi feltöltésnél a böngésző automatikusan PNG-re konvertálja)", ErrUnsupportedFormat)
	case "svg":
		return nil, format, fmt.Errorf("%w: SVG vektoros kép nem támogatott", ErrUnsupportedFormat)
	case "ico":
		img, err := decodeICO(raw)
		if err != nil {
			return nil, format, fmt.Errorf("%w: hibás ICO fájl: %v", ErrUnsupportedFormat, err)
		}
		return img, format, nil
	case "png", "jpeg", "gif":
		cfg, _, err := image.DecodeConfig(bytes.NewReader(raw))
		if err != nil {
			return nil, format, fmt.Errorf("%w: kép fejléc olvasása sikertelen: %v", ErrUnsupportedFormat, err)
		}
		if cfg.Width <= 0 || cfg.Height <= 0 || cfg.Width > MaxDecodeDimension || cfg.Height > MaxDecodeDimension {
			return nil, format, fmt.Errorf("%w: forráskép mérete (%dx%d) kívül esik a biztonságos határon (max. %dx%d)", ErrImageTooLarge, cfg.Width, cfg.Height, MaxDecodeDimension, MaxDecodeDimension)
		}
		if cfg.Width < MinSourceDimension || cfg.Height < MinSourceDimension {
			return nil, format, fmt.Errorf("%w: a forráskép túl kicsi (%dx%d px, minimum %dx%d px)", ErrUnsupportedFormat, cfg.Width, cfg.Height, MinSourceDimension, MinSourceDimension)
		}
		img, _, err := image.Decode(bytes.NewReader(raw))
		if err != nil {
			return nil, format, fmt.Errorf("%w: kép dekódolás sikertelen: %v", ErrUnsupportedFormat, err)
		}
		return img, format, nil
	default:
		return nil, "", fmt.Errorf("%w: csak PNG, JPEG, GIF és ICO képek támogatottak", ErrUnsupportedFormat)
	}
}

// decodeICO extracts the highest-resolution and best-color-depth valid PNG or
// uncompressed 1/4/8/24/32-bit BMP entry from an ICO container.
func decodeICO(raw []byte) (image.Image, error) {
	if len(raw) < 6 {
		return nil, fmt.Errorf("túl rövid ICO fejléc")
	}
	count := int(binary.LittleEndian.Uint16(raw[4:6]))
	if count <= 0 || count > 64 {
		return nil, fmt.Errorf("érvénytelen ICO bejegyzésszám: %d", count)
	}
	if len(raw) < 6+count*16 {
		return nil, fmt.Errorf("csonkolt ICO könyvtár")
	}

	type icoEntry struct {
		w, h   int
		bpp    int
		isPNG  bool
		size   uint32
		offset uint32
	}
	entries := make([]icoEntry, 0, count)
	for i := 0; i < count; i++ {
		off := 6 + i*16
		w := int(raw[off])
		if w == 0 {
			w = 256
		}
		h := int(raw[off+1])
		if h == 0 {
			h = 256
		}
		bpp := int(binary.LittleEndian.Uint16(raw[off+6 : off+8]))
		size := binary.LittleEndian.Uint32(raw[off+8 : off+12])
		dataOff := binary.LittleEndian.Uint32(raw[off+12 : off+16])
		if uint64(dataOff)+uint64(size) > uint64(len(raw)) || size < 16 {
			continue
		}

		payload := raw[dataOff : dataOff+size]
		isPNG := DetectImageFormat(payload) == "png"
		if isPNG {
			cfg, err := png.DecodeConfig(bytes.NewReader(payload))
			if err != nil || cfg.Width <= 0 || cfg.Height <= 0 || cfg.Width > MaxDecodeDimension || cfg.Height > MaxDecodeDimension {
				continue
			}
			w = cfg.Width
			h = cfg.Height
			bpp = pngConfigBitDepth(cfg.ColorModel)
		} else if len(payload) >= 40 {
			headerSize := binary.LittleEndian.Uint32(payload[0:4])
			bw := int(int32(binary.LittleEndian.Uint32(payload[4:8])))
			brawH := int(int32(binary.LittleEndian.Uint32(payload[8:12])))
			bh := brawH / 2
			if bh < 0 {
				bh = -bh
			}
			bbpp := int(binary.LittleEndian.Uint16(payload[14:16]))
			if headerSize >= 40 && bw > 0 && bh > 0 && bw <= MaxDecodeDimension && bh <= MaxDecodeDimension {
				w = bw
				h = bh
				if bbpp > 0 {
					bpp = bbpp
				}
			}
		}

		entries = append(entries, icoEntry{
			w:      w,
			h:      h,
			bpp:    bpp,
			isPNG:  isPNG,
			size:   size,
			offset: dataOff,
		})
	}
	if len(entries) == 0 {
		return nil, fmt.Errorf("nincs használható kép az ICO fájlban")
	}

	sort.SliceStable(entries, func(i, j int) bool {
		areaI := entries[i].w * entries[i].h
		areaJ := entries[j].w * entries[j].h
		if areaI != areaJ {
			return areaI > areaJ
		}
		if entries[i].isPNG != entries[j].isPNG {
			return entries[i].isPNG
		}
		if entries[i].bpp != entries[j].bpp {
			return entries[i].bpp > entries[j].bpp
		}
		return entries[i].size > entries[j].size
	})

	var lastErr error
	for _, e := range entries {
		payload := raw[e.offset : e.offset+e.size]
		if e.isPNG {
			img, err := png.Decode(bytes.NewReader(payload))
			if err == nil {
				return img, nil
			}
			lastErr = err
			continue
		}
		img, err := decodeICOBMP(payload)
		if err == nil {
			return img, nil
		}
		lastErr = err
	}
	if lastErr != nil {
		return nil, lastErr
	}
	return nil, fmt.Errorf("egyik ICO bejegyzés sem dekódolható")
}

func pngConfigBitDepth(cm color.Model) int {
	switch cm {
	case color.NRGBAModel, color.RGBAModel, color.NRGBA64Model, color.RGBA64Model:
		return 32
	case color.Gray16Model:
		return 16
	case color.GrayModel:
		return 8
	default:
		// Paletted PNGs can include full alpha via tRNS; rank them high among PNGs.
		return 32
	}
}

func decodeICOBMP(data []byte) (image.Image, error) {
	if len(data) < 40 {
		return nil, fmt.Errorf("túl rövid DIB fejléc")
	}
	headerSize := binary.LittleEndian.Uint32(data[0:4])
	if headerSize < 40 || int(headerSize) > len(data) {
		return nil, fmt.Errorf("nem támogatott DIB fejléc: %d", headerSize)
	}
	w := int(int32(binary.LittleEndian.Uint32(data[4:8])))
	rawH := int(int32(binary.LittleEndian.Uint32(data[8:12])))
	// ICO BMP height is doubled (XOR image + AND mask).
	h := rawH / 2
	if h < 0 {
		h = -h
	}
	planes := binary.LittleEndian.Uint16(data[12:14])
	bpp := binary.LittleEndian.Uint16(data[14:16])
	compression := binary.LittleEndian.Uint32(data[16:20])
	if planes != 1 || compression != 0 || w <= 0 || h <= 0 || w > MaxDecodeDimension || h > MaxDecodeDimension {
		return nil, fmt.Errorf("nem támogatott ICO BMP kódolás (%dx%d, %dbpp, comp=%d)", w, h, bpp, compression)
	}
	switch bpp {
	case 1, 4, 8, 24, 32:
	default:
		return nil, fmt.Errorf("csak 1/4/8/24/32 bites ICO BMP támogatott (kapott: %d)", bpp)
	}

	topDown := rawH < 0
	pixOff := int(headerSize)

	var palette []color.NRGBA
	if bpp <= 8 {
		colorsUsed := binary.LittleEndian.Uint32(data[32:36])
		paletteCount := uint32(1) << bpp
		if colorsUsed > 0 {
			paletteCount = colorsUsed
		}
		if paletteCount > 256 {
			return nil, fmt.Errorf("érvénytelen ICO BMP palettaméret: %d", paletteCount)
		}
		palBytes := int(paletteCount) * 4
		if pixOff+palBytes > len(data) {
			return nil, fmt.Errorf("csonkolt ICO BMP paletta")
		}
		palette = make([]color.NRGBA, paletteCount)
		for i := 0; i < int(paletteCount); i++ {
			off := pixOff + i*4
			palette[i] = color.NRGBA{
				B: data[off],
				G: data[off+1],
				R: data[off+2],
				A: 255,
			}
		}
		pixOff += palBytes
	}

	rowBytes := ((int(bpp)*w + 31) / 32) * 4
	if pixOff+rowBytes*h > len(data) {
		return nil, fmt.Errorf("csonkolt ICO BMP pixeladat")
	}
	andRowBytes := ((w + 31) / 32) * 4
	andOff := pixOff + rowBytes*h
	hasAND := andOff+andRowBytes*h <= len(data)

	dst := image.NewNRGBA(image.Rect(0, 0, w, h))
	allZeroAlpha := true
	for y := 0; y < h; y++ {
		srcY := y
		if !topDown {
			srcY = h - 1 - y
		}
		row := data[pixOff+srcY*rowBytes : pixOff+(srcY+1)*rowBytes]
		for x := 0; x < w; x++ {
			var c color.NRGBA
			switch bpp {
			case 1:
				idx := int((row[x/8] >> uint(7-(x%8))) & 1)
				if idx < len(palette) {
					c = palette[idx]
				} else {
					c = color.NRGBA{A: 255}
				}
			case 4:
				b := row[x/2]
				var idx int
				if x%2 == 0 {
					idx = int((b >> 4) & 0x0f)
				} else {
					idx = int(b & 0x0f)
				}
				if idx < len(palette) {
					c = palette[idx]
				} else {
					c = color.NRGBA{A: 255}
				}
			case 8:
				idx := int(row[x])
				if idx < len(palette) {
					c = palette[idx]
				} else {
					c = color.NRGBA{A: 255}
				}
			case 24:
				c = color.NRGBA{
					B: row[x*3],
					G: row[x*3+1],
					R: row[x*3+2],
					A: 255,
				}
			case 32:
				a := row[x*4+3]
				if a != 0 {
					allZeroAlpha = false
				}
				c = color.NRGBA{
					B: row[x*4],
					G: row[x*4+1],
					R: row[x*4+2],
					A: a,
				}
			}
			dst.SetNRGBA(x, y, c)
		}
	}
	if (bpp != 32 || allZeroAlpha) && hasAND {
		for y := 0; y < h; y++ {
			srcY := y
			if !topDown {
				srcY = h - 1 - y
			}
			maskRow := data[andOff+srcY*andRowBytes:]
			for x := 0; x < w; x++ {
				byteIdx := x / 8
				bitIdx := uint(7 - (x % 8))
				c := dst.NRGBAAt(x, y)
				if (maskRow[byteIdx]>>bitIdx)&1 == 1 {
					c.A = 0
				} else if allZeroAlpha || bpp != 32 {
					c.A = 255
				}
				dst.SetNRGBA(x, y, c)
			}
		}
	}
	return dst, nil
}

func toNRGBA(src image.Image) *image.NRGBA {
	if n, ok := src.(*image.NRGBA); ok {
		b := n.Bounds()
		if b.Min.X == 0 && b.Min.Y == 0 {
			return n
		}
	}
	b := src.Bounds()
	dst := image.NewNRGBA(image.Rect(0, 0, b.Dx(), b.Dy()))
	for y := 0; y < b.Dy(); y++ {
		for x := 0; x < b.Dx(); x++ {
			dst.Set(x, y, color.NRGBAModel.Convert(src.At(b.Min.X+x, b.Min.Y+y)))
		}
	}
	return dst
}

func resizeImage(src *image.NRGBA, size int, fit FitMode, bg color.NRGBA, hasBG bool) *image.NRGBA {
	sb := src.Bounds()
	sw, sh := sb.Dx(), sb.Dy()

	canvas := image.NewNRGBA(image.Rect(0, 0, size, size))
	if hasBG {
		for y := 0; y < size; y++ {
			for x := 0; x < size; x++ {
				canvas.SetNRGBA(x, y, bg)
			}
		}
	}

	var (
		cropX, cropY, cropW, cropH float64
		dstX, dstY, dstW, dstH     int
	)

	switch fit {
	case FitStretch:
		cropX, cropY, cropW, cropH = 0, 0, float64(sw), float64(sh)
		dstX, dstY, dstW, dstH = 0, 0, size, size

	case FitCover:
		dstX, dstY, dstW, dstH = 0, 0, size, size
		if sw > sh {
			cropW = float64(sh)
			cropH = float64(sh)
			cropX = float64(sw-sh) / 2
			cropY = 0
		} else {
			cropW = float64(sw)
			cropH = float64(sw)
			cropX = 0
			cropY = float64(sh-sw) / 2
		}

	default: // FitContain
		cropX, cropY, cropW, cropH = 0, 0, float64(sw), float64(sh)
		if sw >= sh {
			dstW = size
			dstH = int(math.Round(float64(sh) * float64(size) / float64(sw)))
			if dstH < 1 {
				dstH = 1
			}
			dstX = 0
			dstY = (size - dstH) / 2
		} else {
			dstH = size
			dstW = int(math.Round(float64(sw) * float64(size) / float64(sh)))
			if dstW < 1 {
				dstW = 1
			}
			dstX = (size - dstW) / 2
			dstY = 0
		}
	}

	scaled := resamplePremultiplied(src, cropX, cropY, cropW, cropH, dstW, dstH)
	for y := 0; y < dstH; y++ {
		for x := 0; x < dstW; x++ {
			fg := scaled.NRGBAAt(x, y)
			if hasBG {
				canvas.SetNRGBA(dstX+x, dstY+y, alphaComposite(fg, bg))
			} else {
				canvas.SetNRGBA(dstX+x, dstY+y, fg)
			}
		}
	}
	return canvas
}

// resamplePremultiplied uses area averaging when downscaling and bilinear filtering when upscaling,
// working in premultiplied alpha space to avoid dark fringes around transparent logos.
func resamplePremultiplied(src *image.NRGBA, cropX, cropY, cropW, cropH float64, dstW, dstH int) *image.NRGBA {
	sb := src.Bounds()
	sw, sh := sb.Dx(), sb.Dy()
	dst := image.NewNRGBA(image.Rect(0, 0, dstW, dstH))

	scaleX := cropW / float64(dstW)
	scaleY := cropH / float64(dstH)

	for y := 0; y < dstH; y++ {
		for x := 0; x < dstW; x++ {
			if scaleX > 1.0 || scaleY > 1.0 {
				// Box / area-average integration over the exact source footprint.
				x0 := cropX + float64(x)*scaleX
				x1 := x0 + scaleX
				y0 := cropY + float64(y)*scaleY
				y1 := y0 + scaleY

				ix0 := int(math.Floor(x0))
				ix1 := int(math.Ceil(x1))
				iy0 := int(math.Floor(y0))
				iy1 := int(math.Ceil(y1))

				var sumW, sumA, sumR, sumG, sumB float64
				for sy := iy0; sy < iy1; sy++ {
					cy := clampInt(sy, 0, sh-1)
					wy := math.Min(y1, float64(sy+1)) - math.Max(y0, float64(sy))
					if wy <= 0 {
						continue
					}
					for sx := ix0; sx < ix1; sx++ {
						cx := clampInt(sx, 0, sw-1)
						wx := math.Min(x1, float64(sx+1)) - math.Max(x0, float64(sx))
						if wx <= 0 {
							continue
						}
						w := wx * wy
						c := src.NRGBAAt(cx, cy)
						a := float64(c.A) / 255.0
						aw := w * a
						sumW += w
						sumA += aw
						sumR += float64(c.R) * aw
						sumG += float64(c.G) * aw
						sumB += float64(c.B) * aw
					}
				}
				if sumA <= 0 || sumW <= 0 {
					dst.SetNRGBA(x, y, color.NRGBA{})
				} else {
					dst.SetNRGBA(x, y, color.NRGBA{
						R: clampByte(sumR / sumA),
						G: clampByte(sumG / sumA),
						B: clampByte(sumB / sumA),
						A: clampByte((sumA / sumW) * 255.0),
					})
				}
			} else {
				// Bilinear sampling.
				fx := cropX + (float64(x)+0.5)*scaleX - 0.5
				fy := cropY + (float64(y)+0.5)*scaleY - 0.5
				x0 := int(math.Floor(fx))
				y0 := int(math.Floor(fy))
				tx := fx - float64(x0)
				ty := fy - float64(y0)

				xs := [4]int{clampInt(x0, 0, sw-1), clampInt(x0+1, 0, sw-1), clampInt(x0, 0, sw-1), clampInt(x0+1, 0, sw-1)}
				ys := [4]int{clampInt(y0, 0, sh-1), clampInt(y0, 0, sh-1), clampInt(y0+1, 0, sh-1), clampInt(y0+1, 0, sh-1)}
				ws := [4]float64{(1 - tx) * (1 - ty), tx * (1 - ty), (1 - tx) * ty, tx * ty}

				var sumA, sumR, sumG, sumB float64
				for i := 0; i < 4; i++ {
					c := src.NRGBAAt(xs[i], ys[i])
					a := float64(c.A) / 255.0
					aw := ws[i] * a
					sumA += aw
					sumR += float64(c.R) * aw
					sumG += float64(c.G) * aw
					sumB += float64(c.B) * aw
				}
				if sumA <= 0 {
					dst.SetNRGBA(x, y, color.NRGBA{})
				} else {
					dst.SetNRGBA(x, y, color.NRGBA{
						R: clampByte(sumR / sumA),
						G: clampByte(sumG / sumA),
						B: clampByte(sumB / sumA),
						A: clampByte(sumA * 255.0),
					})
				}
			}
		}
	}
	return dst
}

func encodePNG(img *image.NRGBA, opts Options, bg color.NRGBA, hasBG bool) ([]byte, int, error) {
	enc := png.Encoder{CompressionLevel: png.BestCompression}
	if opts.Quality < 35 {
		enc.CompressionLevel = png.DefaultCompression
	}

	var buf bytes.Buffer
	switch opts.ColorMode {
	case ColorRGBA32:
		if err := enc.Encode(&buf, img); err != nil {
			return nil, 0, err
		}
		return buf.Bytes(), 0, nil

	case ColorRGB24:
		fallbackBG := bg
		if !hasBG {
			fallbackBG = color.NRGBA{R: 0x0f, G: 0x14, B: 0x1b, A: 255}
		}
		b := img.Bounds()
		rgb := image.NewRGBA(b)
		for y := 0; y < b.Dy(); y++ {
			for x := 0; x < b.Dx(); x++ {
				comp := alphaComposite(img.NRGBAAt(x, y), fallbackBG)
				rgb.SetRGBA(x, y, color.RGBA{R: comp.R, G: comp.G, B: comp.B, A: 255})
			}
		}
		if err := enc.Encode(&buf, rgb); err != nil {
			return nil, 0, err
		}
		return buf.Bytes(), 0, nil

	default:
		limit := opts.ColorMode.PaletteLimit()
		if limit <= 0 {
			limit = 256
		}
		// Slight dithering only for higher quality settings and photo-like sources.
		dither := opts.Quality >= 70
		palImg := quantizeMedianCut(img, limit, dither)
		if err := enc.Encode(&buf, palImg); err != nil {
			return nil, 0, err
		}
		return buf.Bytes(), len(palImg.Palette), nil
	}
}

type rgbPixel struct {
	r, g, b uint8
}

type colorBox struct {
	pixels []rgbPixel
}

func (b *colorBox) ranges() (rRange, gRange, bRange uint8, avg color.NRGBA) {
	if len(b.pixels) == 0 {
		return 0, 0, 0, color.NRGBA{A: 255}
	}
	minR, maxR := uint8(255), uint8(0)
	minG, maxG := uint8(255), uint8(0)
	minB, maxB := uint8(255), uint8(0)
	var sumR, sumG, sumB uint64
	for _, p := range b.pixels {
		if p.r < minR {
			minR = p.r
		}
		if p.r > maxR {
			maxR = p.r
		}
		if p.g < minG {
			minG = p.g
		}
		if p.g > maxG {
			maxG = p.g
		}
		if p.b < minB {
			minB = p.b
		}
		if p.b > maxB {
			maxB = p.b
		}
		sumR += uint64(p.r)
		sumG += uint64(p.g)
		sumB += uint64(p.b)
	}
	n := uint64(len(b.pixels))
	avg = color.NRGBA{
		R: uint8(sumR / n),
		G: uint8(sumG / n),
		B: uint8(sumB / n),
		A: 255,
	}
	return maxR - minR, maxG - minG, maxB - minB, avg
}

func (b *colorBox) longestChannel() int {
	rr, gr, br, _ := b.ranges()
	if rr >= gr && rr >= br {
		return 0
	}
	if gr >= br {
		return 1
	}
	return 2
}

// quantizeMedianCut reduces an NRGBA image to an indexed paletted PNG image with up to maxColors entries.
// Transparent pixels (alpha < 128) share palette index 0 with alpha=0 when transparency is present.
func quantizeMedianCut(src *image.NRGBA, maxColors int, allowDither bool) *image.Paletted {
	b := src.Bounds()
	w, h := b.Dx(), b.Dy()

	hasTransparency := false
	opaque := make([]rgbPixel, 0, w*h)
	unique := make(map[rgbPixel]bool, 512)

	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			c := src.NRGBAAt(x, y)
			if c.A < 128 {
				hasTransparency = true
				continue
			}
			p := rgbPixel{r: c.R, g: c.G, b: c.B}
			opaque = append(opaque, p)
			if len(unique) <= maxColors+1 {
				unique[p] = true
			}
		}
	}

	pal := make(color.Palette, 0, maxColors)
	opaqueStart := 0
	colorBudget := maxColors
	if hasTransparency {
		pal = append(pal, color.NRGBA{R: 0, G: 0, B: 0, A: 0})
		opaqueStart = 1
		colorBudget = maxColors - 1
		if colorBudget < 1 {
			colorBudget = 1
		}
	}

	// Exact lossless palette when unique opaque colors already fit within the budget.
	if len(unique) <= colorBudget {
		keys := make([]rgbPixel, 0, len(unique))
		for p := range unique {
			keys = append(keys, p)
		}
		sort.Slice(keys, func(i, j int) bool {
			if keys[i].r != keys[j].r {
				return keys[i].r < keys[j].r
			}
			if keys[i].g != keys[j].g {
				return keys[i].g < keys[j].g
			}
			return keys[i].b < keys[j].b
		})
		for _, p := range keys {
			pal = append(pal, color.NRGBA{R: p.r, G: p.g, B: p.b, A: 255})
		}
		allowDither = false
	} else if len(opaque) > 0 {
		boxes := []*colorBox{{pixels: opaque}}
		for len(boxes) < colorBudget {
			bestIdx := -1
			bestScore := -1
			for i, box := range boxes {
				if len(box.pixels) <= 1 {
					continue
				}
				rr, gr, br, _ := box.ranges()
				maxRange := int(maxUint8(rr, maxUint8(gr, br)))
				if maxRange == 0 {
					continue
				}
				// Favor splitting boxes with wide color span and significant pixel mass.
				score := maxRange * (1 + int(math.Log2(float64(len(box.pixels)))))
				if score > bestScore {
					bestScore = score
					bestIdx = i
				}
			}
			if bestIdx < 0 {
				break
			}
			target := boxes[bestIdx]
			ch := target.longestChannel()
			sort.Slice(target.pixels, func(i, j int) bool {
				switch ch {
				case 0:
					return target.pixels[i].r < target.pixels[j].r
				case 1:
					return target.pixels[i].g < target.pixels[j].g
				default:
					return target.pixels[i].b < target.pixels[j].b
				}
			})
			mid := len(target.pixels) / 2
			boxes[bestIdx] = &colorBox{pixels: target.pixels[:mid]}
			boxes = append(boxes, &colorBox{pixels: target.pixels[mid:]})
		}
		for _, box := range boxes {
			_, _, _, avg := box.ranges()
			pal = append(pal, avg)
		}
	}

	if len(pal) == 0 {
		pal = color.Palette{color.NRGBA{A: 255}}
	}

	out := image.NewPaletted(image.Rect(0, 0, w, h), pal)

	// Working float error buffer only when dithering is enabled on photo-like images.
	var errR, errG, errB []float32
	useDither := allowDither && len(unique) > colorBudget*2
	if useDither {
		n := w * h
		errR = make([]float32, n)
		errG = make([]float32, n)
		errB = make([]float32, n)
	}

	cache := make(map[rgbPixel]uint8, 512)
	palRGB := make([][3]int, len(pal))
	for i, c := range pal {
		n := color.NRGBAModel.Convert(c).(color.NRGBA)
		palRGB[i] = [3]int{int(n.R), int(n.G), int(n.B)}
	}

	findNearest := func(r, g, b uint8) uint8 {
		key := rgbPixel{r: r, g: g, b: b}
		if idx, ok := cache[key]; ok {
			return idx
		}
		best := opaqueStart
		if best >= len(palRGB) {
			best = 0
		}
		bestDist := math.MaxInt
		ir, ig, ib := int(r), int(g), int(b)
		for i := opaqueStart; i < len(palRGB); i++ {
			dr := ir - palRGB[i][0]
			dg := ig - palRGB[i][1]
			db := ib - palRGB[i][2]
			// Perceptually weighted squared RGB distance.
			d := 3*dr*dr + 4*dg*dg + 2*db*db
			if d < bestDist {
				bestDist = d
				best = i
			}
		}
		if len(cache) < 16384 {
			cache[key] = uint8(best)
		}
		return uint8(best)
	}

	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			c := src.NRGBAAt(x, y)
			if c.A < 128 && hasTransparency {
				out.SetColorIndex(x, y, 0)
				continue
			}
			r, g, b := float32(c.R), float32(c.G), float32(c.B)
			if useDither {
				pos := y*w + x
				r += errR[pos]
				g += errG[pos]
				b += errB[pos]
			}
			cr := clampByteFloat(r)
			cg := clampByteFloat(g)
			cb := clampByteFloat(b)
			idx := findNearest(cr, cg, cb)
			out.SetColorIndex(x, y, idx)

			if useDither {
				// Mild (0.75) Floyd-Steinberg diffusion to reduce speckle on brand logos.
				qr := float32(palRGB[idx][0])
				qg := float32(palRGB[idx][1])
				qb := float32(palRGB[idx][2])
				dr := (float32(cr) - qr) * 0.75
				dg := (float32(cg) - qg) * 0.75
				db := (float32(cb) - qb) * 0.75
				diffuse := func(nx, ny int, factor float32) {
					if nx < 0 || nx >= w || ny < 0 || ny >= h {
						return
					}
					if src.NRGBAAt(nx, ny).A < 128 {
						return
					}
					p := ny*w + nx
					errR[p] += dr * factor
					errG[p] += dg * factor
					errB[p] += db * factor
				}
				diffuse(x+1, y, 7.0/16.0)
				diffuse(x-1, y+1, 3.0/16.0)
				diffuse(x, y+1, 5.0/16.0)
				diffuse(x+1, y+1, 1.0/16.0)
			}
		}
	}

	return out
}

func alphaComposite(fg, bg color.NRGBA) color.NRGBA {
	if fg.A == 255 {
		return fg
	}
	if fg.A == 0 {
		return bg
	}
	fa := float64(fg.A) / 255.0
	ba := float64(bg.A) / 255.0
	outA := fa + ba*(1-fa)
	if outA <= 0 {
		return color.NRGBA{}
	}
	r := (float64(fg.R)*fa + float64(bg.R)*ba*(1-fa)) / outA
	g := (float64(fg.G)*fa + float64(bg.G)*ba*(1-fa)) / outA
	b := (float64(fg.B)*fa + float64(bg.B)*ba*(1-fa)) / outA
	return color.NRGBA{
		R: clampByte(r),
		G: clampByte(g),
		B: clampByte(b),
		A: clampByte(outA * 255.0),
	}
}

func parseHexColor(hex string) (color.NRGBA, bool) {
	if !hexColorRe.MatchString(hex) {
		return color.NRGBA{}, false
	}
	r, err1 := strconv.ParseUint(hex[1:3], 16, 8)
	g, err2 := strconv.ParseUint(hex[3:5], 16, 8)
	b, err3 := strconv.ParseUint(hex[5:7], 16, 8)
	if err1 != nil || err2 != nil || err3 != nil {
		return color.NRGBA{}, false
	}
	return color.NRGBA{R: uint8(r), G: uint8(g), B: uint8(b), A: 255}, true
}

func clampInt(v, lo, hi int) int {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

func clampByte(v float64) uint8 {
	if v <= 0 {
		return 0
	}
	if v >= 255 {
		return 255
	}
	return uint8(math.Round(v))
}

func clampByteFloat(v float32) uint8 {
	if v <= 0 {
		return 0
	}
	if v >= 255 {
		return 255
	}
	return uint8(v + 0.5)
}

func maxUint8(a, b uint8) uint8 {
	if a > b {
		return a
	}
	return b
}
