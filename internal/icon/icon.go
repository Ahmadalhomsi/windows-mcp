// Package icon renders the WinMCP Agent icon: a PC monitor with a diagnostic
// pulse on its screen, on a rounded square in the status colour. It is drawn
// procedurally (4×4 supersampled), so every size is pixel-sharp and the tray
// can show the same design in different status colours.
//
// Sizes below 24 px use a simplified glyph (pulse only) because a monitor
// outline is not legible at 16 px.
package icon

import (
	"bytes"
	"encoding/binary"
	"image"
	"image/color"
	"image/png"
	"math"
)

// Status colours.
var (
	Blue   = color.RGBA{0x25, 0x63, 0xEB, 0xFF} // brand / listening, idle
	Orange = color.RGBA{0xEA, 0x58, 0x0C, 0xFF} // a technician is connected
	Gray   = color.RGBA{0x6B, 0x72, 0x80, 0xFF} // paused or waiting for NetBird
	Red    = color.RGBA{0xDC, 0x26, 0x26, 0xFF} // error
)

type pt = [2]float64

// Detailed glyph (≥24 px): monitor + pulse + stand.
var (
	screenPulse = []pt{{0.28, 0.445}, {0.39, 0.445}, {0.45, 0.335}, {0.53, 0.56}, {0.59, 0.415}, {0.63, 0.445}, {0.72, 0.445}}
	// Simplified glyph (<24 px): bold pulse across the tile.
	bigPulse = []pt{{0.15, 0.56}, {0.35, 0.56}, {0.44, 0.30}, {0.56, 0.76}, {0.65, 0.47}, {0.71, 0.56}, {0.85, 0.56}}
)

// shape returns the background coverage and the white-glyph coverage at (x, y).
type shapeFn func(x, y float64) (bg, glyph bool)

func detailed(x, y float64) (bool, bool) {
	if !inRoundRect(x, y, 0.04, 0.04, 0.96, 0.96, 0.22) {
		return false, false
	}
	const w = 0.06 // stroke width of the screen frame
	// Screen frame: ring between outer and inner rounded rectangles.
	outer := inRoundRect(x, y, 0.19-w/2, 0.22-w/2, 0.81+w/2, 0.66+w/2, 0.07+w/2)
	inner := inRoundRect(x, y, 0.19+w/2, 0.22+w/2, 0.81-w/2, 0.66-w/2, math.Max(0.07-w/2, 0.01))
	frame := outer && !inner
	pulse := distPolyline(x, y, screenPulse) <= 0.03
	neck := x >= 0.455 && x <= 0.545 && y >= 0.66 && y <= 0.75
	base := inRoundRect(x, y, 0.33, 0.73, 0.67, 0.80, 0.035)
	return true, frame || pulse || neck || base
}

func simple(x, y float64) (bool, bool) {
	if !inRoundRect(x, y, 0.04, 0.04, 0.96, 0.96, 0.22) {
		return false, false
	}
	return true, distPolyline(x, y, bigPulse) <= 0.055
}

// Render draws the icon at size×size pixels.
func Render(size int, base color.RGBA) *image.NRGBA {
	fn := shapeFn(detailed)
	if size < 24 {
		fn = simple
	}
	top := lighten(base, 0.18) // subtle vertical gradient
	img := image.NewNRGBA(image.Rect(0, 0, size, size))
	const ss = 4
	for py := 0; py < size; py++ {
		for px := 0; px < size; px++ {
			var nBg, nGlyph float64
			for sy := 0; sy < ss; sy++ {
				for sx := 0; sx < ss; sx++ {
					x := (float64(px) + (float64(sx)+0.5)/ss) / float64(size)
					y := (float64(py) + (float64(sy)+0.5)/ss) / float64(size)
					bg, glyph := fn(x, y)
					if bg {
						nBg++
						if glyph {
							nGlyph++
						}
					}
				}
			}
			if nBg == 0 {
				continue
			}
			ty := (float64(py) + 0.5) / float64(size)
			r := lerp(float64(top.R), float64(base.R), ty)
			g := lerp(float64(top.G), float64(base.G), ty)
			b := lerp(float64(top.B), float64(base.B), ty)
			t := nGlyph / nBg
			img.SetNRGBA(px, py, color.NRGBA{
				uint8(lerp(r, 255, t)), uint8(lerp(g, 255, t)), uint8(lerp(b, 255, t)),
				uint8(nBg / (ss * ss) * 255),
			})
		}
	}
	return img
}

func lighten(c color.RGBA, f float64) color.RGBA {
	l := func(v uint8) uint8 { return uint8(lerp(float64(v), 255, f)) }
	return color.RGBA{l(c.R), l(c.G), l(c.B), c.A}
}

func lerp(a, b, t float64) float64 { return a + (b-a)*t }

func inRoundRect(x, y, x0, y0, x1, y1, r float64) bool {
	if x < x0 || x > x1 || y < y0 || y > y1 {
		return false
	}
	cx := math.Max(x0+r, math.Min(x, x1-r))
	cy := math.Max(y0+r, math.Min(y, y1-r))
	return (x-cx)*(x-cx)+(y-cy)*(y-cy) <= r*r
}

func distPolyline(x, y float64, line []pt) float64 {
	best := math.Inf(1)
	for i := 0; i+1 < len(line); i++ {
		best = math.Min(best, distSeg(x, y, line[i], line[i+1]))
	}
	return best
}

func distSeg(x, y float64, a, b pt) float64 {
	dx, dy := b[0]-a[0], b[1]-a[1]
	t := ((x-a[0])*dx + (y-a[1])*dy) / (dx*dx + dy*dy)
	t = math.Max(0, math.Min(1, t))
	return math.Hypot(x-(a[0]+t*dx), y-(a[1]+t*dy))
}

// PNG encodes the icon as PNG.
func PNG(size int, c color.RGBA) []byte {
	var buf bytes.Buffer
	png.Encode(&buf, Render(size, c))
	return buf.Bytes()
}

// TraySizes are the sizes Windows picks from for the notification area (100–300% DPI).
var TraySizes = []int{16, 20, 24, 32, 40, 48, 64}

// AppSizes are the sizes embedded in the executable / standalone .ico.
var AppSizes = []int{16, 20, 24, 32, 40, 48, 64, 128, 256}

// ICO encodes a multi-resolution .ico. Entries up to 64 px are uncompressed
// 32-bit DIBs (loaded reliably by every Windows version); larger ones are PNG.
func ICO(c color.RGBA, sizes ...int) []byte {
	if len(sizes) == 0 {
		sizes = TraySizes
	}
	var data [][]byte
	for _, s := range sizes {
		if s > 64 {
			data = append(data, PNG(s, c))
		} else {
			data = append(data, dib(Render(s, c)))
		}
	}
	var buf bytes.Buffer
	binary.Write(&buf, binary.LittleEndian, [3]uint16{0, 1, uint16(len(sizes))})
	offset := 6 + 16*len(sizes)
	for i, s := range sizes {
		dim := uint8(s) // 256 is encoded as 0
		binary.Write(&buf, binary.LittleEndian, struct {
			W, H, Colors, Reserved uint8
			Planes, BPP            uint16
			Size, Offset           uint32
		}{dim, dim, 0, 0, 1, 32, uint32(len(data[i])), uint32(offset)})
		offset += len(data[i])
	}
	for _, d := range data {
		buf.Write(d)
	}
	return buf.Bytes()
}

func dib(img *image.NRGBA) []byte {
	w, h := img.Rect.Dx(), img.Rect.Dy()
	maskStride := ((w + 31) / 32) * 4
	var buf bytes.Buffer
	binary.Write(&buf, binary.LittleEndian, struct {
		Size                   uint32
		Width, Height          int32
		Planes, BitCount       uint16
		Compression, SizeImage uint32
		XPels, YPels           int32
		ClrUsed, ClrImportant  uint32
	}{40, int32(w), int32(h * 2), 1, 32, 0, uint32(w*h*4 + maskStride*h), 0, 0, 0, 0})
	for y := h - 1; y >= 0; y-- { // bottom-up BGRA
		for x := 0; x < w; x++ {
			c := img.NRGBAAt(x, y)
			buf.Write([]byte{c.B, c.G, c.R, c.A})
		}
	}
	buf.Write(make([]byte, maskStride*h)) // AND mask unused (alpha decides)
	return buf.Bytes()
}
