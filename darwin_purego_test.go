//go:build darwin && !cgo_o

package screenshot

import (
	"errors"
	"image/color"
	"io/fs"
	"runtime"
	"strings"
	"testing"

	"github.com/ebitengine/purego"
	"github.com/ebitengine/purego/objc"
)

func TestNSError(t *testing.T) {
	if err := loadFrameworks(); err != nil {
		t.Fatal(err)
	}
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	pool := objc.ID(objc.GetClass("NSAutoreleasePool")).Send(selAlloc).Send(selInit)
	defer pool.Send(selDrain)

	const domain = "com.apple.ScreenCaptureKit.SCStreamErrorDomain"
	for _, tt := range []struct {
		domain string
		code   int
		denied bool
	}{
		{domain, -3801, true},
		{domain, -3802, false},
		{"TestDomain", -3801, false},
	} {
		d := objc.ID(objc.GetClass("NSString")).Send(objc.RegisterName("stringWithUTF8String:"), tt.domain)
		nsErr := objc.ID(objc.GetClass("NSError")).Send(objc.RegisterName("errorWithDomain:code:userInfo:"), d, tt.code, objc.ID(0))
		err := nsError("prefix", nsErr)
		if !strings.HasPrefix(err.Error(), "prefix: ") || errors.Is(err, fs.ErrPermission) != tt.denied {
			t.Errorf("nsError(%s, %d) = %v, want denied = %v", tt.domain, tt.code, err, tt.denied)
		}
	}
}

func TestWaitForCapture(t *testing.T) {
	retained := 0
	retain := func(v uintptr) uintptr { retained++; return v }
	got, err := waitForCapture("capture", retain, func(block objc.Block) {
		block.Invoke(uintptr(42), objc.ID(0))
	}, captureTimeout)
	if err != nil || got != 42 || retained != 1 {
		t.Fatalf("synchronous reply: got %d, %v, retained %d", got, err, retained)
	}
	got, err = waitForCapture("capture", retain, func(block objc.Block) {
		block.Invoke(uintptr(0), objc.ID(0))
	}, captureTimeout)
	if err == nil || got != 0 || retained != 1 {
		t.Fatalf("nil image: got %d, %v, retained %d", got, err, retained)
	}

	var late objc.Block
	got, err = waitForCapture("capture", retain, func(block objc.Block) {
		late = block.Copy() // The framework keeps its own reference until completion.
	}, 0)
	defer late.Release()
	if err == nil || !strings.Contains(err.Error(), "timed out") || got != 0 {
		t.Fatalf("missing reply: got %d, %v", got, err)
	}
	late.Invoke(uintptr(43), objc.ID(0))
	if retained != 1 {
		t.Error("retained an image after timeout")
	}
}

func TestActiveDisplayList(t *testing.T) {
	if err := loadFrameworks(); err != nil {
		t.Fatal(err)
	}
	old := cgGetActiveDisplayList
	defer func() { cgGetActiveDisplayList = old }()
	cgGetActiveDisplayList = func(maxDisplays uint32, ids, count *uint32) int32 {
		*count = min(maxDisplays, 9)
		return 0
	}
	ids, err := activeDisplayList()
	if err != nil || len(ids) != 9 {
		t.Fatalf("expanded list: got %d displays, %v", len(ids), err)
	}
	cgGetActiveDisplayList = func(uint32, *uint32, *uint32) int32 { return 1000 }
	if NumActiveDisplays() != 0 || !GetDisplayBounds(0).Empty() {
		t.Fatal("display query should return empty results on failure")
	}
	if _, err := Capture(0, 0, 1, 1); err == nil || !strings.Contains(err.Error(), "1000") {
		t.Fatalf("display query failure returned %v", err)
	}
}

func TestCaptureSyntheticPixels(t *testing.T) {
	if err := loadFrameworks(); err != nil {
		t.Fatal(err)
	}
	// Build a real CGImage with a red top-right pixel and a blue bottom-right
	// pixel. Only the display and its source image are simulated.
	var setFill func(uintptr, float64, float64, float64, float64)
	var fillRect func(uintptr, cgRect)
	var createImage func(uintptr) uintptr
	purego.RegisterLibFunc(&setFill, purego.RTLD_DEFAULT, "CGContextSetRGBFillColor")
	purego.RegisterLibFunc(&fillRect, purego.RTLD_DEFAULT, "CGContextFillRect")
	purego.RegisterLibFunc(&createImage, purego.RTLD_DEFAULT, "CGBitmapContextCreateImage")
	space := cgColorSpaceCreateWithName(kCGColorSpaceSRGB)
	if space == 0 {
		t.Fatal("cannot create sRGB colorspace")
	}
	defer cgColorSpaceRelease(space)
	ctx := cgBitmapContextCreate(nil, 2, 2, 8, 8, space, kCGImageAlphaNoneSkipLast)
	if ctx == 0 {
		t.Fatal("cannot create synthetic bitmap")
	}
	defer cgContextRelease(ctx)
	setFill(ctx, 1, 0, 0, 1)
	fillRect(ctx, cgRect{1, 1, 1, 1})
	setFill(ctx, 0, 0, 1, 1)
	fillRect(ctx, cgRect{1, 0, 1, 1})

	list, bounds := cgGetActiveDisplayList, cgDisplayBounds
	useKit, capture := useScreenCaptureKit, cgDisplayCreateImageForRect
	defer func() {
		cgGetActiveDisplayList, cgDisplayBounds = list, bounds
		useScreenCaptureKit, cgDisplayCreateImageForRect = useKit, capture
	}()
	cgGetActiveDisplayList = func(_ uint32, ids, count *uint32) int32 {
		*ids, *count = 7, 1
		return 0
	}
	cgDisplayBounds = func(uint32) cgRect { return cgRect{-2, -2, 2, 2} }
	useScreenCaptureKit = false
	cgDisplayCreateImageForRect = func(id uint32, r cgRect) uintptr {
		if id != 7 || r != (cgRect{0, 0, 2, 2}) {
			t.Fatalf("unexpected source: display %d, %v", id, r)
		}
		return createImage(ctx)
	}
	img, err := Capture(-1, -2, 2, 3)
	if err != nil {
		t.Fatal(err)
	}
	black := color.RGBA{A: 255}
	want := []color.RGBA{{R: 255, A: 255}, black, {B: 255, A: 255}, black, black, black}
	for i, pixel := range want {
		if got := img.RGBAAt(i%2, i/2); got != pixel {
			t.Errorf("pixel %d: got %v, want %v", i, got, pixel)
		}
	}
}
