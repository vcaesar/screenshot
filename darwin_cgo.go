//go:build cgo && darwin && cgo_o

package screenshot

/*
#cgo CFLAGS: -x objective-c -fobjc-arc
#cgo LDFLAGS: -framework CoreGraphics -framework CoreFoundation -framework Foundation -framework ScreenCaptureKit
#include <CoreGraphics/CoreGraphics.h>
#include <stdlib.h>
#include <string.h>
#if __MAC_OS_X_VERSION_MAX_ALLOWED >= 140000
#include <ScreenCaptureKit/ScreenCaptureKit.h>

API_AVAILABLE(macos(12.3))
static bool permissionDenied(NSError *error) {
    return error.code == SCStreamErrorUserDeclined && [error.domain isEqualToString:SCStreamErrorDomain];
}
#endif

static CGImageRef capture(CGDirectDisplayID displayID, CGRect rect, CFTypeRef *cachedContent,
                          int64_t timeout, char **message, bool *denied) {
#if __MAC_OS_X_VERSION_MAX_ALLOWED >= 140000
    if (@available(macOS 14.0, *)) {
        @autoreleasepool {
            // Only ARC-managed state is captured by the blocks. A late completion
            // must not access the caller's pointers or leak its result.
            dispatch_semaphore_t done = dispatch_semaphore_create(0);
            __block NSError *failure = nil;
            if (!*cachedContent) {
                __block SCShareableContent *result = nil;
                [SCShareableContent getShareableContentWithCompletionHandler:^(SCShareableContent *content, NSError *error) {
                    result = content;
                    failure = error;
                    dispatch_semaphore_signal(done);
                }];
                if (dispatch_semaphore_wait(done, dispatch_time(DISPATCH_TIME_NOW, timeout))) {
                    *message = strdup("timed out getting shareable content");
                    return NULL;
                }
                if (failure || !result) {
                    *denied = permissionDenied(failure);
                    *message = strdup(failure.localizedDescription.UTF8String ?: "cannot get shareable content");
                    return NULL;
                }
                *cachedContent = CFBridgingRetain(result);
            }
            SCShareableContent *content = (__bridge SCShareableContent *)*cachedContent;
            SCDisplay *target = nil;
            for (SCDisplay *display in content.displays) {
                if (display.displayID == displayID) {
                    target = display;
                    break;
                }
            }
            if (!target) {
                *message = strdup("display not found in shareable content");
                return NULL;
            }
            SCContentFilter *filter = [[SCContentFilter alloc] initWithDisplay:target excludingWindows:@[]];
            SCStreamConfiguration *config = [[SCStreamConfiguration alloc] init];
            if (!filter || !config) {
                *message = strdup("cannot configure screen capture");
                return NULL;
            }
            config.sourceRect = rect;
            config.width = rect.size.width;
            config.height = rect.size.height;
            config.showsCursor = NO;
            __block id result = nil;
            [SCScreenshotManager captureImageWithFilter:filter
                                          configuration:config
                                      completionHandler:^(CGImageRef img, NSError *error) {
                result = (__bridge id)img;
                failure = error;
                dispatch_semaphore_signal(done);
            }];
            if (dispatch_semaphore_wait(done, dispatch_time(DISPATCH_TIME_NOW, timeout))) {
                *message = strdup("timed out getting image");
                return NULL;
            }
            if (failure || !result) {
                *denied = permissionDenied(failure);
                *message = strdup(failure.localizedDescription.UTF8String ?: "no image returned");
                return NULL;
            }
            return (__bridge_retained CGImageRef)result;
        }
    }
#endif
#if __ENVIRONMENT_MAC_OS_X_VERSION_MIN_REQUIRED__ < 140000
    return CGDisplayCreateImageForRect(displayID, rect);
#else
    return NULL;
#endif
}
*/
import "C"

import (
	"errors"
	"fmt"
	"image"
	"io/fs"
	"runtime"
	"unsafe"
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

	colorSpace := C.CGColorSpaceCreateWithName(C.kCGColorSpaceSRGB)
	if colorSpace == 0 {
		return nil, errors.New("cannot create colorspace")
	}
	defer C.CGColorSpaceRelease(colorSpace)

	var pinner runtime.Pinner
	pinner.Pin(&img.Pix[0])
	defer pinner.Unpin()

	ctx := C.CGBitmapContextCreate(unsafe.Pointer(&img.Pix[0]), C.size_t(width), C.size_t(height), 8,
		C.size_t(img.Stride), colorSpace, C.kCGImageAlphaNoneSkipLast)
	if ctx == 0 {
		return nil, errors.New("cannot create bitmap context")
	}
	defer C.CGContextRelease(ctx)

	var content C.CFTypeRef
	defer func() {
		if content != 0 {
			C.CFRelease(content)
		}
	}()
	bounds := cgRect{float64(x), float64(y), float64(width), float64(height)}
	for _, id := range ids {
		src, dst, ok := captureRects(cgDisplayBounds(id), bounds)
		if !ok {
			continue
		}

		var message *C.char
		var denied C.bool
		captured := C.capture(C.CGDirectDisplayID(id), src.native(), &content, C.int64_t(captureTimeout), &message, &denied)
		if captured == 0 {
			if message != nil {
				defer C.free(unsafe.Pointer(message))
				if denied {
					return nil, fmt.Errorf("cannot capture display %d: %w: %s", id, fs.ErrPermission, C.GoString(message))
				}
				return nil, fmt.Errorf("cannot capture display %d: %s", id, C.GoString(message))
			}
			return nil, fmt.Errorf("cannot capture display %d", id)
		}
		C.CGContextDrawImage(ctx, dst.native(), captured)
		C.CGImageRelease(captured)
	}

	setOpaque(img.Pix)
	return img, nil
}

// The cgo build links the frameworks at build time.
func loadFrameworks() error { return nil }

func cgGetActiveDisplayList(maxDisplays uint32, ids, count *uint32) int32 {
	return int32(C.CGGetActiveDisplayList(C.uint32_t(maxDisplays), (*C.CGDirectDisplayID)(ids), (*C.uint32_t)(count)))
}

func cgDisplayBounds(id uint32) cgRect {
	b := C.CGDisplayBounds(C.CGDirectDisplayID(id))
	return cgRect{float64(b.origin.x), float64(b.origin.y), float64(b.size.width), float64(b.size.height)}
}

func (r cgRect) native() C.CGRect {
	return C.CGRect{
		origin: C.CGPoint{x: C.CGFloat(r.X), y: C.CGFloat(r.Y)},
		size:   C.CGSize{width: C.CGFloat(r.W), height: C.CGFloat(r.H)},
	}
}
