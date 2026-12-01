//go:build windows

package tools

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image"
	"image/jpeg"
	"image/png"

	"github.com/kbinani/screenshot"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"golang.org/x/image/draw"
)

func registerScreenshot(s *mcp.Server, env *Env) {
	type shotIn struct {
		Display  *int   `json:"display,omitempty" jsonschema:"display index (0-based); omit to capture every display (POS PCs often have a customer-facing second screen)"`
		MaxWidth int    `json:"max_width,omitempty" jsonschema:"downscale to this width in pixels (default 1600)"`
		Format   string `json:"format,omitempty" jsonschema:"jpeg (default, smaller) or png (sharper text)"`
	}
	add(s, env, CatScreen, &mcp.Tool{
		Name: "take_screenshot",
		Description: "Capture the screen of the logged-in user (what the cashier currently sees) to inspect error dialogs or a frozen UI. " +
			"Shows customer screen content: use only when needed.",
	}, func(ctx context.Context, in shotIn) (*mcp.CallToolResult, error) {
		n := screenshot.NumActiveDisplays()
		if n == 0 {
			return nil, errors.New("no active display (is a user logged in and the session unlocked?)")
		}
		var idx []int
		if in.Display != nil {
			if *in.Display < 0 || *in.Display >= n {
				return nil, fmt.Errorf("display %d out of range (0-%d)", *in.Display, n-1)
			}
			idx = []int{*in.Display}
		} else {
			for i := 0; i < min(n, 4); i++ {
				idx = append(idx, i)
			}
		}
		maxW := clamp(in.MaxWidth, 1600, 320, 3840)
		res := &mcp.CallToolResult{}
		for _, i := range idx {
			b := screenshot.GetDisplayBounds(i)
			img, err := screenshot.CaptureRect(b)
			if err != nil {
				return nil, fmt.Errorf("capture display %d: %w (the session may be locked or on the secure desktop)", i, err)
			}
			data, mime, w, h, err := encodeImage(img, maxW, in.Format)
			if err != nil {
				return nil, err
			}
			res.Content = append(res.Content,
				&mcp.TextContent{Text: fmt.Sprintf("display %d of %d: %dx%d at (%d,%d), sent as %dx%d",
					i, n, b.Dx(), b.Dy(), b.Min.X, b.Min.Y, w, h)},
				&mcp.ImageContent{Data: data, MIMEType: mime})
		}
		return res, nil
	})
}

func encodeImage(src image.Image, maxW int, format string) ([]byte, string, int, int, error) {
	b := src.Bounds()
	w, h := b.Dx(), b.Dy()
	if w > maxW {
		h = h * maxW / w
		w = maxW
		dst := image.NewRGBA(image.Rect(0, 0, w, h))
		draw.CatmullRom.Scale(dst, dst.Bounds(), src, b, draw.Src, nil)
		src = dst
	}
	var buf bytes.Buffer
	if format == "png" {
		if err := png.Encode(&buf, src); err != nil {
			return nil, "", 0, 0, err
		}
		return buf.Bytes(), "image/png", w, h, nil
	}
	if err := jpeg.Encode(&buf, src, &jpeg.Options{Quality: 80}); err != nil {
		return nil, "", 0, 0, err
	}
	return buf.Bytes(), "image/jpeg", w, h, nil
}
