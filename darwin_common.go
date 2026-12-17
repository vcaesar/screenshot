//go:build darwin && (!cgo_o || cgo)

package screenshot

import (
	"fmt"
	"image"
	"time"
)

const captureTimeout = 30 * time.Second

// cgRect matches the memory layout of CGRect on 64-bit macOS (CGFloat is float64).
type cgRect struct {
	X, Y, W, H float64
}

func NumActiveDisplays() int {
	if loadFrameworks() != nil {
		return 0
	}
	var count uint32
	if cgGetActiveDisplayList(0, nil, &count) != 0 {
		return 0
	}
	return int(count)
}

func GetDisplayBounds(displayIndex int) image.Rectangle {
	if displayIndex < 0 {
		return image.Rectangle{}
	}
	// CGGetActiveDisplayList returns the main display first.
	ids, err := activeDisplayList()
	if err != nil || displayIndex >= len(ids) {
		return image.Rectangle{}
	}
	// CGDisplayBounds already uses the upper-left of the main display as origin, y-axis downward.
	b := cgDisplayBounds(ids[displayIndex])
	return image.Rect(int(b.X), int(b.Y), int(b.X+b.W), int(b.Y+b.H))
}

func activeDisplayList() ([]uint32, error) {
	if err := loadFrameworks(); err != nil {
		return nil, err
	}
	// Fetch the IDs and actual count together. Retry only if the array filled up.
	for size := uint32(8); ; size *= 2 {
		ids := make([]uint32, size)
		var count uint32
		if code := cgGetActiveDisplayList(size, &ids[0], &count); code != 0 {
			return nil, fmt.Errorf("cannot list active displays: CGError %d", code)
		}
		if count < size {
			return ids[:count], nil
		}
	}
}

// Both inputs and the display-local source use a top-left origin. Only the
// destination bitmap needs a bottom-left origin, relative to the capture.
func captureRects(display, capture cgRect) (src, dst cgRect, ok bool) {
	r, ok := intersectRect(display, capture)
	if !ok {
		return cgRect{}, cgRect{}, false
	}
	r = evenRect(r, display)
	src = cgRect{r.X - display.X, r.Y - display.Y, r.W, r.H}
	dst = cgRect{r.X - capture.X, capture.Y + capture.H - (r.Y + r.H), r.W, r.H}
	return src, dst, true
}

func intersectRect(a, b cgRect) (cgRect, bool) {
	x0, y0 := max(a.X, b.X), max(a.Y, b.Y)
	x1, y1 := min(a.X+a.W, b.X+b.W), min(a.Y+a.H, b.Y+b.H)
	if x1 <= x0 || y1 <= y0 {
		return cgRect{}, false
	}
	return cgRect{x0, y0, x1 - x0, y1 - y0}, true
}

// CGDisplayCreateImageForRect may fail on odd sizes. Grow only where the
// display has room: drawing a clipped image into a larger rect stretches it.
func evenRect(r, bounds cgRect) cgRect {
	if int(r.W)%2 != 0 && r.W < bounds.W {
		r.W++
		if r.X+r.W > bounds.X+bounds.W {
			r.X--
		}
	}
	if int(r.H)%2 != 0 && r.H < bounds.H {
		r.H++
		if r.Y+r.H > bounds.Y+bounds.H {
			r.Y--
		}
	}
	return r
}

// setOpaque sets the alpha byte of every RGBX pixel to 255.
func setOpaque(pix []byte) {
	for i := 3; i < len(pix); i += 4 {
		pix[i] = 255
	}
}
