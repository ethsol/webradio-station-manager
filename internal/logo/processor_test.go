package logo

import (
	"bytes"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"image"
	"image/color"
	"image/gif"
	"image/jpeg"
	"image/png"
	"testing"
)

func makeTestRGBA(w, h int, transparentBorder bool) *image.NRGBA {
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			if transparentBorder && (x < 10 || y < 10 || x >= w-10 || y >= h-10) {
				img.SetNRGBA(x, y, color.NRGBA{0, 0, 0, 0})
				continue
			}
			img.SetNRGBA(x, y, color.NRGBA{
				R: uint8((x * 255) / max(1, w-1)),
				G: uint8((y * 255) / max(1, h-1)),
				B: uint8(((x + y) * 127) / max(1, w+h-2)),
				A: 255,
			})
		}
	}
	return img
}

func encodeTestPNG(t *testing.T, img image.Image) []byte {
	t.Helper()
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatalf("png.Encode: %v", err)
	}
	return buf.Bytes()
}

func encodeTestJPEG(t *testing.T, img image.Image) []byte {
	t.Helper()
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: 90}); err != nil {
		t.Fatalf("jpeg.Encode: %v", err)
	}
	return buf.Bytes()
}

func encodeTestGIF(t *testing.T, img image.Image) []byte {
	t.Helper()
	var buf bytes.Buffer
	if err := gif.Encode(&buf, img, &gif.Options{NumColors: 64}); err != nil {
		t.Fatalf("gif.Encode: %v", err)
	}
	return buf.Bytes()
}

func makeTestICOWithPNG(t *testing.T, pngBytes []byte, w, h int) []byte {
	t.Helper()
	var buf bytes.Buffer
	// ICONDIR header (6 bytes)
	buf.Write([]byte{0, 0, 1, 0, 1, 0})
	// ICONDIRENTRY (16 bytes)
	entry := make([]byte, 16)
	entry[0] = byte(w)
	entry[1] = byte(h)
	binary.LittleEndian.PutUint16(entry[4:6], 1)
	binary.LittleEndian.PutUint16(entry[6:8], 32)
	binary.LittleEndian.PutUint32(entry[8:12], uint32(len(pngBytes)))
	binary.LittleEndian.PutUint32(entry[12:16], 22)
	buf.Write(entry)
	buf.Write(pngBytes)
	return buf.Bytes()
}

func makeTestICOWithBMP32(w, h int) []byte {
	pixBytes := w * h * 4
	andRow := ((w + 31) / 32) * 4
	andBytes := andRow * h
	dibSize := 40 + pixBytes + andBytes

	var buf bytes.Buffer
	buf.Write([]byte{0, 0, 1, 0, 1, 0})
	entry := make([]byte, 16)
	entry[0] = byte(w)
	entry[1] = byte(h)
	binary.LittleEndian.PutUint16(entry[4:6], 1)
	binary.LittleEndian.PutUint16(entry[6:8], 32)
	binary.LittleEndian.PutUint32(entry[8:12], uint32(dibSize))
	binary.LittleEndian.PutUint32(entry[12:16], 22)
	buf.Write(entry)

	dib := make([]byte, dibSize)
	binary.LittleEndian.PutUint32(dib[0:4], 40)
	binary.LittleEndian.PutUint32(dib[4:8], uint32(w))
	binary.LittleEndian.PutUint32(dib[8:12], uint32(h*2))
	binary.LittleEndian.PutUint16(dib[12:14], 1)
	binary.LittleEndian.PutUint16(dib[14:16], 32)
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			off := 40 + (y*w+x)*4
			dib[off] = uint8((x + y) * 200 / max(1, w+h-2)) // B
			dib[off+1] = uint8(y * 200 / max(1, h-1))       // G
			dib[off+2] = uint8(x * 200 / max(1, w-1))       // R
			dib[off+3] = 255                                // A
		}
	}
	buf.Write(dib)
	return buf.Bytes()
}

func TestProcessFormatsAndColorModes(t *testing.T) {
	src := makeTestRGBA(320, 200, true)
	inputs := []struct {
		name string
		data []byte
		fmt  string
	}{
		{"png", encodeTestPNG(t, src), "png"},
		{"jpeg", encodeTestJPEG(t, src), "jpeg"},
		{"gif", encodeTestGIF(t, src), "gif"},
		{"ico_png", makeTestICOWithPNG(t, encodeTestPNG(t, makeTestRGBA(64, 64, false)), 64, 64), "ico"},
		{"ico_bmp", makeTestICOWithBMP32(32, 32), "ico"},
	}

	for _, in := range inputs {
		t.Run(in.name, func(t *testing.T) {
			res, err := Process(in.data, DefaultOptions())
			if err != nil {
				t.Fatalf("Process(%s): %v", in.name, err)
			}
			if res.SourceFormat != in.fmt {
				t.Errorf("SourceFormat = %q, want %q", res.SourceFormat, in.fmt)
			}
			if res.Width != ArtworkDimension || res.Height != ArtworkDimension {
				t.Errorf("dimensions = %dx%d, want %dx%d", res.Width, res.Height, ArtworkDimension, ArtworkDimension)
			}
			if res.SizeBytes > MaxLogoFileBytes {
				t.Errorf("size %d exceeds firmware max %d", res.SizeBytes, MaxLogoFileBytes)
			}
			if DetectImageFormat(res.Data) != "png" {
				t.Errorf("output is not valid PNG")
			}
			decoded, err := png.Decode(bytes.NewReader(res.Data))
			if err != nil {
				t.Fatalf("decode output PNG: %v", err)
			}
			if decoded.Bounds().Dx() != ArtworkDimension || decoded.Bounds().Dy() != ArtworkDimension {
				t.Errorf("decoded bounds = %v", decoded.Bounds())
			}
		})
	}
}

func TestProcessColorDepthAndFitModes(t *testing.T) {
	src := encodeTestPNG(t, makeTestRGBA(300, 150, true))

	modes := []struct {
		mode       ColorMode
		wantPalMax int
		wantPal    bool
	}{
		{ColorPalette16, 16, true},
		{ColorPalette64, 64, true},
		{ColorPalette128, 128, true},
		{ColorPalette256, 256, true},
		{ColorRGBA32, 0, false},
		{ColorRGB24, 0, false},
	}

	for _, tc := range modes {
		t.Run(string(tc.mode), func(t *testing.T) {
			opts := Options{
				Size:      80,
				Fit:       FitContain,
				ColorMode: tc.mode,
				Quality:   85,
			}
			res, err := Process(src, opts)
			if err != nil {
				t.Fatalf("Process(%s): %v", tc.mode, err)
			}
			img, err := png.Decode(bytes.NewReader(res.Data))
			if err != nil {
				t.Fatalf("png.Decode: %v", err)
			}
			if tc.wantPal {
				pal, ok := img.(*image.Paletted)
				if !ok {
					t.Fatalf("expected *image.Paletted for %s, got %T", tc.mode, img)
				}
				if len(pal.Palette) == 0 || len(pal.Palette) > tc.wantPalMax {
					t.Errorf("palette length %d out of 1..%d", len(pal.Palette), tc.wantPalMax)
				}
			}
			if tc.mode == ColorRGB24 {
				_, _, _, a := img.At(0, 0).RGBA()
				if a != 0xffff {
					t.Errorf("expected opaque corner in rgb24, got alpha=%d", a)
				}
			}
			if tc.mode == ColorRGBA32 || tc.mode == ColorPalette256 {
				_, _, _, a := img.At(0, 0).RGBA()
				if a != 0 {
					t.Errorf("expected transparent padding in contain mode (%s), got alpha=%d", tc.mode, a)
				}
			}
		})
	}

	// Cover mode fills edge pixels (no transparent padding).
	coverRes, err := Process(encodeTestPNG(t, makeTestRGBA(300, 150, false)), Options{
		Size:      96,
		Fit:       FitCover,
		ColorMode: ColorRGBA32,
		Quality:   90,
	})
	if err != nil {
		t.Fatalf("Process(cover): %v", err)
	}
	coverImg, _ := png.Decode(bytes.NewReader(coverRes.Data))
	if _, _, _, a := coverImg.At(0, 0).RGBA(); a != 0xffff {
		t.Errorf("cover mode corner expected opaque, got alpha=%d", a)
	}

	// Reject unsupported/corrupt formats and invalid options.
	if _, err := Process([]byte(`<svg xmlns="http://www.w3.org/2000/svg"></svg>`), DefaultOptions()); !errors.Is(err, ErrUnsupportedFormat) {
		t.Errorf("expected ErrUnsupportedFormat for SVG, got %v", err)
	}
	webpCorrupt := append([]byte("RIFF\x20\x00\x00\x00WEBP"), make([]byte, 16)...)
	if _, err := Process(webpCorrupt, DefaultOptions()); !errors.Is(err, ErrUnsupportedFormat) {
		t.Errorf("expected ErrUnsupportedFormat for corrupt WebP, got %v", err)
	}
	if _, err := Process(src, Options{Size: 512, Fit: FitContain, ColorMode: ColorPalette256, Quality: 80}); !errors.Is(err, ErrInvalidOptions) {
		t.Errorf("expected ErrInvalidOptions for size > 256, got %v", err)
	}
}

func TestProcessWebPLosslessAndLossy(t *testing.T) {
	// 32x32 RGBA lossless (VP8L) WebP with transparent border.
	const losslessB64 = "UklGRlgAAABXRUJQVlA4TEsAAAAvH8AHEBcgEEjCH2hYgWxynPwXoEAgCWt/ohHmP+DegYIAQBJPkhP4Zd4ErAUR/Z+A8n6Ff2mNAAIDmHsKUN8YwNxbACvQGvmfngMA"
	// 32x32 RGB lossy (VP8) WebP.
	const lossyB64 = "UklGRl4BAABXRUJQVlA4IFIBAADQDACdASogACAAPm00lkgkIyIhKAgAgA2JbACdMoRwN4t+RnMd7NthtAHmCcAf0n7gPcB/IOcA/qG6A+0D3/+kA/u/+A9VX+wewB6AHkzfs98D/7GftV7HZMcZ78y0JTKfq+IJfkwYXzJOqrTNKJAA/v98Mv/VPs/6oVfMJEZRerjV+2faXaM0iOhzBmvb/luEJs/DiPX+a1/BZ/nqJkUVCT3iEC8THExGc0LJCyP3mndfjbqSFhMvrhdmwU4zHcmR3UimmByC/i0ExtJ13watfExAZl0S3xnY02yH8YvExGBLbI+Egvv2h/L33LF9Z9f2i3H8ec+AJA+TrWf3bE4NRdV5uoGUWVY0iDJxMcYsYEQsQcIC9fFDQzjLC1toTmGME1NsHXGLX1Gqodq8MplQqo6WONMQWjxYEKiU/GDpZ/SfVzTQ4nrwZYZVKVNHHbEAAA=="

	for _, tc := range []struct {
		name             string
		b64              string
		checkTransparent bool
	}{
		{"lossless_rgba", losslessB64, true},
		{"lossy_vp8", lossyB64, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			raw, err := base64.StdEncoding.DecodeString(tc.b64)
			if err != nil {
				t.Fatalf("base64 decode: %v", err)
			}
			res, err := Process(raw, DefaultOptions())
			if err != nil {
				t.Fatalf("Process(%s WebP): %v", tc.name, err)
			}
			if res.SourceFormat != "webp" {
				t.Errorf("SourceFormat = %q, want webp", res.SourceFormat)
			}
			if res.SourceWidth != 32 || res.SourceHeight != 32 {
				t.Errorf("source dims = %dx%d, want 32x32", res.SourceWidth, res.SourceHeight)
			}
			if res.Width != ArtworkDimension || res.Height != ArtworkDimension {
				t.Errorf("output dims = %dx%d, want %dx%d", res.Width, res.Height, ArtworkDimension, ArtworkDimension)
			}
			img, err := png.Decode(bytes.NewReader(res.Data))
			if err != nil {
				t.Fatalf("png.Decode output: %v", err)
			}
			if tc.checkTransparent {
				if _, _, _, a := img.At(0, 0).RGBA(); a != 0 {
					t.Errorf("expected transparent corner preserved from lossless WebP, got alpha=%d", a)
				}
			}
		})
	}
}

func TestExtractHTMLIcons(t *testing.T) {
	html := `<!doctype html><html><head>
		<link rel="icon" type="image/svg+xml" href="/logo.svg">
		<link rel="shortcut icon" href="/favicon.ico">
		<link rel="icon" type="image/png" sizes="192x192" href="/icons/icon-192.png">
		<link rel="apple-touch-icon" sizes="180x180" href="/apple-touch-icon.png">
		<meta property="og:image" content="https://cdn.example.org/og.jpg">
		<meta name="twitter:image" content="/tw.png">
	</head></html>`

	cands := ExtractHTMLIcons(html, "https://radio.example.org/player/")
	if len(cands) != 5 {
		t.Fatalf("expected 5 candidates (SVG skipped), got %d: %+v", len(cands), cands)
	}
	if cands[0].URL != "https://radio.example.org/apple-touch-icon.png" {
		t.Errorf("expected apple-touch-icon ranked first, got %q", cands[0].URL)
	}
	foundOG := false
	for _, c := range cands {
		if c.URL == "https://cdn.example.org/og.jpg" {
			foundOG = true
		}
	}
	if !foundOG {
		t.Errorf("og:image candidate missing: %+v", cands)
	}
}

func buildICOBMPPaletted(w, h, bpp int, pal []color.NRGBA, colorsUsed uint32, pixelIdx func(x, y int) uint8, transparent func(x, y int) bool) []byte {
	palCount := len(pal)
	palBytes := palCount * 4
	rowBytes := ((bpp*w + 31) / 32) * 4
	pixBytes := rowBytes * h
	andRowBytes := ((w + 31) / 32) * 4
	andBytes := andRowBytes * h
	dib := make([]byte, 40+palBytes+pixBytes+andBytes)

	binary.LittleEndian.PutUint32(dib[0:4], 40)
	binary.LittleEndian.PutUint32(dib[4:8], uint32(w))
	binary.LittleEndian.PutUint32(dib[8:12], uint32(h*2))
	binary.LittleEndian.PutUint16(dib[12:14], 1)
	binary.LittleEndian.PutUint16(dib[14:16], uint16(bpp))
	binary.LittleEndian.PutUint32(dib[32:36], colorsUsed)

	for i, c := range pal {
		off := 40 + i*4
		dib[off] = c.B
		dib[off+1] = c.G
		dib[off+2] = c.R
		dib[off+3] = 0
	}

	pixOff := 40 + palBytes
	andOff := pixOff + pixBytes
	for y := 0; y < h; y++ {
		// BMP bottom-up order.
		srcY := h - 1 - y
		row := dib[pixOff+srcY*rowBytes:]
		andRow := dib[andOff+srcY*andRowBytes:]
		for x := 0; x < w; x++ {
			idx := pixelIdx(x, y)
			switch bpp {
			case 1:
				if idx&1 == 1 {
					row[x/8] |= 1 << uint(7-(x%8))
				}
			case 4:
				if x%2 == 0 {
					row[x/2] |= (idx & 0x0f) << 4
				} else {
					row[x/2] |= idx & 0x0f
				}
			case 8:
				row[x] = idx
			}
			if transparent != nil && transparent(x, y) {
				andRow[x/8] |= 1 << uint(7-(x%8))
			}
		}
	}
	return dib
}

func buildMultiICO(items []struct {
	w, h    int
	bpp     uint16
	payload []byte
}) []byte {
	var buf bytes.Buffer
	header := make([]byte, 6)
	binary.LittleEndian.PutUint16(header[2:4], 1)
	binary.LittleEndian.PutUint16(header[4:6], uint16(len(items)))
	buf.Write(header)

	offset := uint32(6 + len(items)*16)
	for _, it := range items {
		entry := make([]byte, 16)
		if it.w < 256 {
			entry[0] = byte(it.w)
		}
		if it.h < 256 {
			entry[1] = byte(it.h)
		}
		binary.LittleEndian.PutUint16(entry[4:6], 1)
		binary.LittleEndian.PutUint16(entry[6:8], it.bpp)
		binary.LittleEndian.PutUint32(entry[8:12], uint32(len(it.payload)))
		binary.LittleEndian.PutUint32(entry[12:16], offset)
		buf.Write(entry)
		offset += uint32(len(it.payload))
	}
	for _, it := range items {
		buf.Write(it.payload)
	}
	return buf.Bytes()
}

func buildSolidBMP32DIB(w, h int, c color.NRGBA) []byte {
	pixBytes := w * h * 4
	andRow := ((w + 31) / 32) * 4
	andBytes := andRow * h
	dib := make([]byte, 40+pixBytes+andBytes)
	binary.LittleEndian.PutUint32(dib[0:4], 40)
	binary.LittleEndian.PutUint32(dib[4:8], uint32(w))
	binary.LittleEndian.PutUint32(dib[8:12], uint32(h*2))
	binary.LittleEndian.PutUint16(dib[12:14], 1)
	binary.LittleEndian.PutUint16(dib[14:16], 32)
	for i := 0; i < w*h; i++ {
		off := 40 + i*4
		dib[off] = c.B
		dib[off+1] = c.G
		dib[off+2] = c.R
		dib[off+3] = c.A
	}
	return dib
}

func TestDecodeICOPalettedBMPs(t *testing.T) {
	red := color.NRGBA{R: 220, G: 20, B: 30, A: 255}
	green := color.NRGBA{R: 20, G: 200, B: 40, A: 255}
	blue := color.NRGBA{R: 30, G: 60, B: 230, A: 255}
	yellow := color.NRGBA{R: 240, G: 220, B: 10, A: 255}

	tests := []struct {
		name       string
		bpp        int
		pal        []color.NRGBA
		colorsUsed uint32
		idxFn      func(x, y int) uint8
		wantTopL   color.NRGBA
		wantBotR   color.NRGBA
	}{
		{
			name: "1bpp",
			bpp:  1,
			pal:  []color.NRGBA{red, blue},
			idxFn: func(x, y int) uint8 {
				if x >= 4 {
					return 1
				}
				return 0
			},
			wantTopL: color.NRGBA{0, 0, 0, 0}, // AND-masked transparent at (0,0)
			wantBotR: blue,
		},
		{
			name:       "4bpp_subset_palette",
			bpp:        4,
			pal:        []color.NRGBA{red, green, blue, yellow},
			colorsUsed: 4,
			idxFn: func(x, y int) uint8 {
				if x == 1 && y == 0 {
					return 1 // odd nibble test
				}
				if x >= 4 {
					return 3
				}
				return 2
			},
			wantTopL: color.NRGBA{0, 0, 0, 0},
			wantBotR: yellow,
		},
		{
			name:       "8bpp_subset_palette",
			bpp:        8,
			pal:        []color.NRGBA{red, green, blue, yellow},
			colorsUsed: 4,
			idxFn: func(x, y int) uint8 {
				if x >= 4 {
					return 1
				}
				return 2
			},
			wantTopL: color.NRGBA{0, 0, 0, 0},
			wantBotR: green,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			dib := buildICOBMPPaletted(16, 16, tc.bpp, tc.pal, tc.colorsUsed, tc.idxFn, func(x, y int) bool {
				return x == 0 && y == 0
			})
			ico := buildMultiICO([]struct {
				w, h    int
				bpp     uint16
				payload []byte
			}{{w: 16, h: 16, bpp: uint16(tc.bpp), payload: dib}})

			img, err := decodeICO(ico)
			if err != nil {
				t.Fatalf("decodeICO(%s): %v", tc.name, err)
			}
			n := toNRGBA(img)
			if got := n.NRGBAAt(0, 0); got.A != tc.wantTopL.A {
				t.Errorf("pixel (0,0) alpha = %d, want %d", got.A, tc.wantTopL.A)
			}
			if got := n.NRGBAAt(15, 15); got != tc.wantBotR {
				t.Errorf("pixel (15,15) = %+v, want %+v", got, tc.wantBotR)
			}
			if tc.bpp == 4 {
				if got := n.NRGBAAt(1, 0); got != green {
					t.Errorf("odd nibble pixel (1,0) = %+v, want %+v", got, green)
				}
			}
			if _, err := Process(ico, DefaultOptions()); err != nil {
				t.Fatalf("Process(%s): %v", tc.name, err)
			}
		})
	}
}

func TestDecodeICOSelectsBestEntry(t *testing.T) {
	red := color.NRGBA{R: 255, G: 0, B: 0, A: 255}
	green := color.NRGBA{R: 0, G: 255, B: 0, A: 255}
	blue := color.NRGBA{R: 0, G: 0, B: 255, A: 255}

	small8 := buildICOBMPPaletted(16, 16, 8, []color.NRGBA{red}, 1, func(x, y int) uint8 { return 0 }, nil)
	mid8 := buildICOBMPPaletted(32, 32, 8, []color.NRGBA{red}, 1, func(x, y int) uint8 { return 0 }, nil)
	mid32 := buildSolidBMP32DIB(32, 32, green)

	pngImg := image.NewNRGBA(image.Rect(0, 0, 32, 32))
	for y := 0; y < 32; y++ {
		for x := 0; x < 32; x++ {
			pngImg.SetNRGBA(x, y, blue)
		}
	}
	midPNG := encodeTestPNG(t, pngImg)
	large32 := buildSolidBMP32DIB(48, 48, green)

	t.Run("prefers_larger_32bit_over_16x16_8bit", func(t *testing.T) {
		ico := buildMultiICO([]struct {
			w, h    int
			bpp     uint16
			payload []byte
		}{
			{w: 16, h: 16, bpp: 8, payload: small8},
			{w: 48, h: 48, bpp: 0, payload: large32}, // bpp=0 in dir entry; DIB header reports 32
		})
		img, err := decodeICO(ico)
		if err != nil {
			t.Fatalf("decodeICO: %v", err)
		}
		if img.Bounds().Dx() != 48 || img.Bounds().Dy() != 48 {
			t.Fatalf("got %dx%d, want 48x48", img.Bounds().Dx(), img.Bounds().Dy())
		}
		if got := toNRGBA(img).NRGBAAt(0, 0); got != green {
			t.Errorf("got color %+v, want %+v", got, green)
		}
	})

	t.Run("prefers_32bit_over_8bit_at_same_size", func(t *testing.T) {
		ico := buildMultiICO([]struct {
			w, h    int
			bpp     uint16
			payload []byte
		}{
			{w: 32, h: 32, bpp: 8, payload: mid8},
			{w: 32, h: 32, bpp: 32, payload: mid32},
		})
		img, err := decodeICO(ico)
		if err != nil {
			t.Fatalf("decodeICO: %v", err)
		}
		if got := toNRGBA(img).NRGBAAt(0, 0); got != green {
			t.Errorf("got color %+v, want %+v", got, green)
		}
	})

	t.Run("prefers_png_over_bmp_at_same_size", func(t *testing.T) {
		ico := buildMultiICO([]struct {
			w, h    int
			bpp     uint16
			payload []byte
		}{
			{w: 32, h: 32, bpp: 32, payload: mid32},
			{w: 32, h: 32, bpp: 32, payload: midPNG},
		})
		img, err := decodeICO(ico)
		if err != nil {
			t.Fatalf("decodeICO: %v", err)
		}
		if got := toNRGBA(img).NRGBAAt(0, 0); got != blue {
			t.Errorf("got color %+v, want %+v", got, blue)
		}
	})
}

func TestProcessRejectsTinyAndBlankImages(t *testing.T) {
	// 1x1 transparent PNG (lazy-load placeholder)
	px1 := image.NewNRGBA(image.Rect(0, 0, 1, 1))
	if _, err := Process(encodeTestPNG(t, px1), DefaultOptions()); !errors.Is(err, ErrUnsupportedFormat) {
		t.Errorf("expected 1x1 transparent PNG rejected, got %v", err)
	}

	// 15x15 non-blank PNG (below 16x16 minimum)
	small15 := encodeTestPNG(t, makeTestRGBA(15, 15, false))
	if _, err := Process(small15, DefaultOptions()); !errors.Is(err, ErrUnsupportedFormat) {
		t.Errorf("expected 15x15 PNG rejected, got %v", err)
	}

	// 16x16 non-blank PNG should pass
	ok16 := encodeTestPNG(t, makeTestRGBA(16, 16, false))
	if _, err := Process(ok16, DefaultOptions()); err != nil {
		t.Errorf("expected 16x16 valid PNG accepted, got %v", err)
	}

	// 136x136 completely transparent PNG (every pixel alpha == 0)
	blankTrans := image.NewNRGBA(image.Rect(0, 0, 136, 136))
	if _, err := Process(encodeTestPNG(t, blankTrans), DefaultOptions()); !errors.Is(err, ErrUnsupportedFormat) {
		t.Errorf("expected 136x136 fully transparent PNG rejected, got %v", err)
	}

	// 136x136 solid single-color opaque PNG (blank white block)
	blankWhite := image.NewNRGBA(image.Rect(0, 0, 136, 136))
	for y := 0; y < 136; y++ {
		for x := 0; x < 136; x++ {
			blankWhite.SetNRGBA(x, y, color.NRGBA{R: 255, G: 255, B: 255, A: 255})
		}
	}
	if _, err := Process(encodeTestPNG(t, blankWhite), DefaultOptions()); !errors.Is(err, ErrUnsupportedFormat) {
		t.Errorf("expected 136x136 solid white placeholder PNG rejected, got %v", err)
	}

	// 32x32 ICO containing a fully transparent PNG
	blank32 := encodeTestPNG(t, image.NewNRGBA(image.Rect(0, 0, 32, 32)))
	icoBlank := makeTestICOWithPNG(t, blank32, 32, 32)
	if _, err := Process(icoBlank, DefaultOptions()); !errors.Is(err, ErrUnsupportedFormat) {
		t.Errorf("expected blank 32x32 ICO rejected, got %v", err)
	}

	// Valid single-color logo silhouette on a transparent background should pass.
	mono := image.NewNRGBA(image.Rect(0, 0, 32, 32))
	for y := 8; y < 24; y++ {
		for x := 8; x < 24; x++ {
			mono.SetNRGBA(x, y, color.NRGBA{R: 255, G: 255, B: 255, A: 255})
		}
	}
	if _, err := Process(encodeTestPNG(t, mono), DefaultOptions()); err != nil {
		t.Errorf("expected monochrome silhouette on transparent background accepted, got %v", err)
	}
}
