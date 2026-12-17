//go:build darwin && !cgo_o

package screenshot

import (
	"errors"
	"fmt"
	"image"
	"io/fs"
	"runtime"
	"sync"
	"time"
	"unsafe"

	"github.com/ebitengine/purego"
	"github.com/ebitengine/purego/objc"
)

const kCGImageAlphaNoneSkipLast = 5

var (
	cgGetActiveDisplayList      func(maxDisplays uint32, ids *uint32, count *uint32) int32
	cgDisplayBounds             func(id uint32) cgRect
	cgDisplayCreateImageForRect func(id uint32, r cgRect) uintptr
	cgImageRetain               func(img uintptr) uintptr
	cgImageRelease              func(img uintptr)
	cgColorSpaceCreateWithName  func(name uintptr) uintptr
	cgColorSpaceRelease         func(colorSpace uintptr)
	cgBitmapContextCreate       func(data unsafe.Pointer, width, height, bitsPerComponent, bytesPerRow uintptr, colorSpace uintptr, bitmapInfo uint32) uintptr
	cgContextDrawImage          func(ctx uintptr, r cgRect, img uintptr)
	cgContextRelease            func(ctx uintptr)

	kCGColorSpaceSRGB uintptr

	// msgSendRect sends a message whose only argument is a CGRect.
	msgSendRect func(id objc.ID, sel objc.SEL, r cgRect)

	// useScreenCaptureKit is true when SCScreenshotManager (macOS 14+) is available.
	useScreenCaptureKit bool
)

var loadFrameworks = sync.OnceValue(func() error {
	cg, err := purego.Dlopen("/System/Library/Frameworks/CoreGraphics.framework/CoreGraphics", purego.RTLD_NOW|purego.RTLD_GLOBAL)
	if err != nil {
		return err
	}
	syms := []struct {
		name string
		fn   any
	}{
		{"CGGetActiveDisplayList", &cgGetActiveDisplayList},
		{"CGDisplayBounds", &cgDisplayBounds},
		{"CGImageRetain", &cgImageRetain},
		{"CGImageRelease", &cgImageRelease},
		{"CGColorSpaceCreateWithName", &cgColorSpaceCreateWithName},
		{"CGColorSpaceRelease", &cgColorSpaceRelease},
		{"CGBitmapContextCreate", &cgBitmapContextCreate},
		{"CGContextDrawImage", &cgContextDrawImage},
		{"CGContextRelease", &cgContextRelease},
	}
	for _, s := range syms {
		addr, err := purego.Dlsym(cg, s.name)
		if err != nil {
			return err
		}
		purego.RegisterFunc(s.fn, addr)
	}
	srgb, err := purego.Dlsym(cg, "kCGColorSpaceSRGB")
	if err != nil {
		return err
	}
	kCGColorSpaceSRGB = **(**uintptr)(unsafe.Pointer(&srgb))

	if _, err := purego.Dlopen("/System/Library/Frameworks/Foundation.framework/Foundation", purego.RTLD_NOW|purego.RTLD_GLOBAL); err != nil {
		return err
	}
	libobjc, err := purego.Dlopen("/usr/lib/libobjc.A.dylib", purego.RTLD_NOW|purego.RTLD_GLOBAL)
	if err != nil {
		return err
	}
	msgSend, err := purego.Dlsym(libobjc, "objc_msgSend")
	if err != nil {
		return err
	}
	purego.RegisterFunc(&msgSendRect, msgSend)

	// ScreenCaptureKit is preferred; CGDisplayCreateImageForRect is the fallback for older macOS.
	_, sckErr := purego.Dlopen("/System/Library/Frameworks/ScreenCaptureKit.framework/ScreenCaptureKit", purego.RTLD_NOW|purego.RTLD_GLOBAL)
	useScreenCaptureKit = sckErr == nil && objc.GetClass("SCScreenshotManager") != 0
	if !useScreenCaptureKit {
		addr, err := purego.Dlsym(cg, "CGDisplayCreateImageForRect")
		if err != nil {
			return fmt.Errorf("no screen capture API available: %w", err)
		}
		purego.RegisterFunc(&cgDisplayCreateImageForRect, addr)
	}
	return nil
})

var (
	selAlloc             = objc.RegisterName("alloc")
	selInit              = objc.RegisterName("init")
	selRelease           = objc.RegisterName("release")
	selRetain            = objc.RegisterName("retain")
	selDrain             = objc.RegisterName("drain")
	selArray             = objc.RegisterName("array")
	selCount             = objc.RegisterName("count")
	selObjectAtIndex     = objc.RegisterName("objectAtIndex:")
	selDisplays          = objc.RegisterName("displays")
	selDisplayID         = objc.RegisterName("displayID")
	selGetContent        = objc.RegisterName("getShareableContentWithCompletionHandler:")
	selInitWithDisplay   = objc.RegisterName("initWithDisplay:excludingWindows:")
	selSetSourceRect     = objc.RegisterName("setSourceRect:")
	selSetWidth          = objc.RegisterName("setWidth:")
	selSetHeight         = objc.RegisterName("setHeight:")
	selSetShowsCursor    = objc.RegisterName("setShowsCursor:")
	selCaptureWithFilter = objc.RegisterName("captureImageWithFilter:configuration:completionHandler:")
	selCode              = objc.RegisterName("code")
	selDomain            = objc.RegisterName("domain")
	selLocalizedDesc     = objc.RegisterName("localizedDescription")
	selUTF8String        = objc.RegisterName("UTF8String")
)

func Capture(x, y, width, height int) (*image.RGBA, error) {
	if width <= 0 || height <= 0 {
		return nil, errors.New("width or height should be > 0")
	}
	ids, err := activeDisplayList()
	if err != nil {
		return nil, err
	}
	img, err := createImage(image.Rect(0, 0, width, height))
	if err != nil {
		return nil, err
	}

	colorSpace := cgColorSpaceCreateWithName(kCGColorSpaceSRGB)
	if colorSpace == 0 {
		return nil, errors.New("cannot create colorspace")
	}
	defer cgColorSpaceRelease(colorSpace)

	// The bitmap context writes into img.Pix after cgBitmapContextCreate returns.
	var pinner runtime.Pinner
	pinner.Pin(&img.Pix[0])
	defer pinner.Unpin()

	ctx := cgBitmapContextCreate(unsafe.Pointer(&img.Pix[0]), uintptr(width), uintptr(height), 8,
		uintptr(img.Stride), colorSpace, kCGImageAlphaNoneSkipLast)
	if ctx == 0 {
		return nil, errors.New("cannot create bitmap context")
	}
	defer cgContextRelease(ctx)

	bounds := cgRect{float64(x), float64(y), float64(width), float64(height)}
	var content objc.ID
	for _, id := range ids {
		src, dst, ok := captureRects(cgDisplayBounds(id), bounds)
		if !ok {
			continue
		}

		// Fetch shareable content lazily, only once a display actually needs capturing.
		if useScreenCaptureKit && content == 0 {
			// Autoreleased objects must be drained on the same OS thread.
			runtime.LockOSThread()
			defer runtime.UnlockOSThread()
			pool := objc.ID(objc.GetClass("NSAutoreleasePool")).Send(selAlloc).Send(selInit)
			defer pool.Send(selDrain)

			if content, err = shareableContent(); err != nil {
				return nil, err
			}
			defer content.Send(selRelease)
		}

		var captured uintptr
		if useScreenCaptureKit {
			captured, err = captureScreenCaptureKit(content, id, src)
			if err != nil {
				return nil, err
			}
		} else {
			captured = cgDisplayCreateImageForRect(id, src)
			if captured == 0 {
				return nil, fmt.Errorf("cannot capture display %d", id)
			}
		}
		// Draw with the original image profile so Quartz converts it to sRGB.
		cgContextDrawImage(ctx, dst, captured)
		cgImageRelease(captured)
	}

	setOpaque(img.Pix)
	return img, nil
}

// ScreenCaptureKit owns the completion block until it finishes. Only retain a
// result if the callback wins the race with the timeout, even for a late reply.
func waitForCapture[T ~uintptr](msg string, retain func(T) T, start func(objc.Block), timeout time.Duration) (T, error) {
	var value T
	var err error
	var once sync.Once
	done := make(chan struct{})
	block := objc.NewBlock(func(_ objc.Block, result T, nsErr objc.ID) {
		once.Do(func() {
			switch {
			case nsErr != 0:
				err = nsError(msg, nsErr)
			case result == 0:
				err = errors.New(msg)
			default:
				value = retain(result)
			}
			close(done)
		})
	})
	defer block.Release()
	start(block)
	select {
	case <-done:
	case <-time.After(timeout):
		once.Do(func() { err = fmt.Errorf("%s: timed out", msg) })
	}
	return value, err
}

// shareableContent returns a retained SCShareableContent; the caller must release it.
func shareableContent() (objc.ID, error) {
	return waitForCapture("cannot get shareable content", func(content objc.ID) objc.ID {
		return content.Send(selRetain)
	}, func(block objc.Block) {
		objc.ID(objc.GetClass("SCShareableContent")).Send(selGetContent, block)
	}, captureTimeout)
}

func captureScreenCaptureKit(content objc.ID, id uint32, rect cgRect) (uintptr, error) {
	var target objc.ID
	displays := content.Send(selDisplays)
	for i := range objc.Send[uint](displays, selCount) {
		d := displays.Send(selObjectAtIndex, i)
		if objc.Send[uint32](d, selDisplayID) == id {
			target = d
			break
		}
	}
	if target == 0 {
		return 0, fmt.Errorf("display %d not found in shareable content", id)
	}

	excluded := objc.ID(objc.GetClass("NSArray")).Send(selArray)
	filter := objc.ID(objc.GetClass("SCContentFilter")).Send(selAlloc).Send(selInitWithDisplay, target, excluded)
	if filter == 0 {
		return 0, errors.New("cannot create display filter")
	}
	defer filter.Send(selRelease)

	config := objc.ID(objc.GetClass("SCStreamConfiguration")).Send(selAlloc).Send(selInit)
	if config == 0 {
		return 0, errors.New("cannot create stream configuration")
	}
	defer config.Send(selRelease)
	msgSendRect(config, selSetSourceRect, rect)
	config.Send(selSetWidth, uint(rect.W))
	config.Send(selSetHeight, uint(rect.H))
	config.Send(selSetShowsCursor, false)

	return waitForCapture("cannot capture display", cgImageRetain, func(block objc.Block) {
		objc.ID(objc.GetClass("SCScreenshotManager")).Send(selCaptureWithFilter, filter, config, block)
	}, captureTimeout)
}

// nsError wraps an NSError's localized description; it must be called while err is still alive.
func nsError(msg string, err objc.ID) error {
	const scStreamErrorUserDeclined = -3801
	desc := objc.Send[string](err.Send(selLocalizedDesc), selUTF8String)
	if objc.Send[int](err, selCode) == scStreamErrorUserDeclined &&
		objc.Send[string](err.Send(selDomain), selUTF8String) == "com.apple.ScreenCaptureKit.SCStreamErrorDomain" {
		return fmt.Errorf("%s: %w: %s", msg, fs.ErrPermission, desc)
	}
	return fmt.Errorf("%s: %s", msg, desc)
}
