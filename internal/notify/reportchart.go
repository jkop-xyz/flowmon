package notify

import (
	"bytes"
	"encoding/base64"
	"image"
	"image/color"
	"image/png"
	"time"
)

// Bar is one bar of the usage chart: the bytes downloaded and uploaded in a span.
type Bar struct {
	Start   time.Time
	In, Out float64
}

var (
	chartDown = color.RGBA{0x25, 0x63, 0xeb, 0xff}
	chartUp   = color.RGBA{0xf5, 0x9e, 0x0b, 0xff}
	chartGrid = color.RGBA{0xe5, 0xe7, 0xeb, 0xff}
	chartBase = color.RGBA{0x9c, 0xa3, 0xaf, 0xff}
)

// chartPNG draws bars stacked, download below upload, on a white card 2x the size it is
// shown at, so it stays sharp on phones. There is no text in it: the message says what the
// colours are.
func chartPNG(bars []Bar) ([]byte, error) {
	const w, h, pad = 1024, 280, 16
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	fill := func(r image.Rectangle, c color.Color) {
		r = r.Intersect(img.Rect)
		for y := r.Min.Y; y < r.Max.Y; y++ {
			for x := r.Min.X; x < r.Max.X; x++ {
				img.Set(x, y, c)
			}
		}
	}
	fill(img.Rect, color.White)
	top, bottom := pad, h-pad
	for i := 0; i <= 4; i++ {
		y := top + (bottom-top)*i/4
		fill(image.Rect(pad, y, w-pad, y+2), chartGrid)
	}
	var peak float64
	for _, b := range bars {
		peak = max(peak, b.In+b.Out)
	}
	if n := len(bars); n > 0 && peak > 0 {
		slot := float64(w-2*pad) / float64(n)
		gap := min(slot*0.2, 6)
		height := float64(bottom - top)
		for i, b := range bars {
			x0 := pad + int(float64(i)*slot+gap/2)
			x1 := pad + int(float64(i+1)*slot-gap/2)
			if x1 <= x0 {
				x1 = x0 + 1
			}
			in := int(b.In / peak * height)
			out := int(b.Out / peak * height)
			if b.In > 0 && in == 0 {
				in = 1
			}
			fill(image.Rect(x0, bottom-in, x1, bottom), chartDown)
			fill(image.Rect(x0, bottom-in-out, x1, bottom-in), chartUp)
		}
	}
	fill(image.Rect(pad, bottom, w-pad, bottom+2), chartBase)
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func base64Std(b []byte) string { return base64.StdEncoding.EncodeToString(b) }
