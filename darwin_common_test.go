//go:build darwin && (!cgo_o || cgo)

package screenshot

import (
	"errors"
	"image"
	"io/fs"
	"testing"
)

func TestIntersectRect(t *testing.T) {
	tests := []struct {
		name string
		a, b cgRect
		want cgRect
		ok   bool
	}{
		{"overlap", cgRect{0, 0, 100, 100}, cgRect{50, 25, 100, 100}, cgRect{50, 25, 50, 75}, true},
		{"contained", cgRect{0, 0, 100, 100}, cgRect{10, 10, 20, 20}, cgRect{10, 10, 20, 20}, true},
		{"negative origin", cgRect{-1920, 0, 1920, 1080}, cgRect{-100, 0, 200, 50}, cgRect{-100, 0, 100, 50}, true},
		{"touching edge", cgRect{0, 0, 100, 100}, cgRect{100, 0, 50, 50}, cgRect{}, false},
		{"disjoint", cgRect{0, 0, 10, 10}, cgRect{20, 20, 10, 10}, cgRect{}, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, ok := intersectRect(tt.a, tt.b)
			if got != tt.want || ok != tt.ok {
				t.Errorf("intersectRect(%v, %v) = %v, %v; want %v, %v", tt.a, tt.b, got, ok, tt.want, tt.ok)
			}
		})
	}
}

func TestCaptureRects(t *testing.T) {
	main := cgRect{0, 0, 1440, 900}
	above := cgRect{-100, -1080, 1920, 1080}
	both := cgRect{50, -20, 40, 70}
	odd := cgRect{-1441, -901, 1441, 901}
	for _, tt := range []struct {
		name                       string
		display, capture, src, dst cgRect
	}{
		{"main", main, both, cgRect{50, 0, 40, 50}, cgRect{0, 0, 40, 50}},
		{"above", above, both, cgRect{150, 1060, 40, 20}, cgRect{0, 50, 40, 20}},
		{"grow inside", main, cgRect{10, 10, 33, 17}, cgRect{10, 10, 34, 18}, cgRect{0, -1, 34, 18}},
		{"top right", main, cgRect{1439, 0, 1, 1}, cgRect{1438, 0, 2, 2}, cgRect{-1, -1, 2, 2}},
		{"bottom right", main, cgRect{1439, 899, 1, 1}, cgRect{1438, 898, 2, 2}, cgRect{-1, 0, 2, 2}},
		{"full odd display", odd, odd, cgRect{0, 0, 1441, 901}, cgRect{0, 0, 1441, 901}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			src, dst, ok := captureRects(tt.display, tt.capture)
			if !ok || src != tt.src || dst != tt.dst {
				t.Errorf("got src %v dst %v ok %v, want src %v dst %v", src, dst, ok, tt.src, tt.dst)
			}
		})
	}
}

func TestSetOpaque(t *testing.T) {
	pix := []byte{1, 2, 3, 0, 4, 5, 6, 9}
	setOpaque(pix)
	want := []byte{1, 2, 3, 255, 4, 5, 6, 255}
	if string(pix) != string(want) {
		t.Errorf("got %v, want %v", pix, want)
	}
}

func TestDisplayFuncs(t *testing.T) {
	if b := GetDisplayBounds(-1); !b.Empty() {
		t.Errorf("negative display index: got %v, want empty", b)
	}
	n := NumActiveDisplays()
	if b := GetDisplayBounds(n); !b.Empty() {
		t.Errorf("out of range display index: got %v, want empty", b)
	}
	if n == 0 {
		t.Skip("no active display")
	}
	b := GetDisplayBounds(0)
	if b.Min != (image.Point{}) || b.Dx() <= 0 || b.Dy() <= 0 {
		t.Errorf("unexpected main display bounds %v", b)
	}
	for i := 1; i < n; i++ {
		if b := GetDisplayBounds(i); b.Empty() {
			t.Errorf("display %d has empty bounds", i)
		}
	}
}

func TestCaptureOffscreen(t *testing.T) {
	// No display intersects, so no capture API (or Screen Recording permission) is needed.
	img, err := Capture(-1<<20, -1<<20, 4, 2)
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < len(img.Pix); i += 4 {
		if px := img.Pix[i : i+4]; string(px) != "\x00\x00\x00\xff" {
			t.Fatalf("pixel %d = %v, want opaque black", i/4, px)
		}
	}
}

func TestCaptureInvalidSize(t *testing.T) {
	for _, size := range []image.Point{{0, 10}, {10, 0}, {-1, 1}, {1, -1}} {
		if _, err := Capture(0, 0, size.X, size.Y); err == nil {
			t.Errorf("expected error for size %v", size)
		}
	}
}

func TestCapturePixels(t *testing.T) {
	if NumActiveDisplays() == 0 {
		t.Skip("no active display")
	}
	img, err := Capture(0, 0, 33, 17)
	if errors.Is(err, fs.ErrPermission) {
		t.Skip(err)
	}
	if err != nil {
		t.Fatal(err)
	}
	if img.Rect != image.Rect(0, 0, 33, 17) {
		t.Fatalf("bounds = %v", img.Rect)
	}
	for i := 3; i < len(img.Pix); i += 4 {
		if img.Pix[i] != 255 {
			t.Fatalf("pixel %d alpha = %d, want 255", i/4, img.Pix[i])
		}
	}
}
