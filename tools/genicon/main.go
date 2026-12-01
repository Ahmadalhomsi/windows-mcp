// Command genicon regenerates the committed icon assets from internal/icon.
//
//	go run ./tools/genicon            # writes assets/icon.ico, assets/icon.png, assets/icon-preview.png
//
// Run it after changing the design in internal/icon, then commit assets/.
package main

import (
	"bytes"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"os"
	"path/filepath"

	"winmcp/internal/icon"
)

func main() {
	dir := "assets"
	if len(os.Args) > 1 {
		dir = os.Args[1]
	}
	must(os.MkdirAll(dir, 0o755))
	must(os.WriteFile(filepath.Join(dir, "icon.ico"), icon.ICO(icon.Blue, icon.AppSizes...), 0o644))
	must(os.WriteFile(filepath.Join(dir, "icon.png"), icon.PNG(256, icon.Blue), 0o644))
	must(os.WriteFile(filepath.Join(dir, "icon-preview.png"), preview(), 0o644))
	fmt.Println("icons written to", dir)
}

// preview renders every size in every status colour on light and dark strips.
func preview() []byte {
	sizes := []int{16, 24, 32, 48, 64, 128}
	colors := []color.RGBA{icon.Blue, icon.Orange, icon.Gray, icon.Red}
	const pad = 16
	w := pad
	for _, s := range sizes {
		w += s + pad
	}
	rowH := 128 + 2*pad
	img := image.NewRGBA(image.Rect(0, 0, w, rowH*len(colors)*2))
	for ci, c := range colors {
		for bi, bg := range []color.RGBA{{0xF3, 0xF4, 0xF6, 0xFF}, {0x1F, 0x29, 0x37, 0xFF}} {
			y0 := (ci*2 + bi) * rowH
			draw.Draw(img, image.Rect(0, y0, w, y0+rowH), &image.Uniform{bg}, image.Point{}, draw.Src)
			x := pad
			for _, s := range sizes {
				ic := icon.Render(s, c)
				y := y0 + pad + (128-s)/2
				draw.Draw(img, image.Rect(x, y, x+s, y+s), ic, image.Point{}, draw.Over)
				x += s + pad
			}
		}
	}
	var buf bytes.Buffer
	png.Encode(&buf, img)
	return buf.Bytes()
}

func must(err error) {
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
