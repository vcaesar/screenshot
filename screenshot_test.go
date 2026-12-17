package screenshot

import (
	"errors"
	"io/fs"
	"runtime"
	"testing"
)

func TestCaptureRect(t *testing.T) {
	bounds := GetDisplayBounds(0)
	_, err := CaptureRect(bounds)
	if runtime.GOOS == "darwin" && errors.Is(err, fs.ErrPermission) {
		t.Skip(err)
	}
	if err != nil {
		t.Error(err)
	}
}

func BenchmarkCaptureRect(t *testing.B) {
	bounds := GetDisplayBounds(0)
	t.ResetTimer()
	for i := 0; i < t.N; i++ {
		_, err := CaptureRect(bounds)
		if err != nil {
			t.Error(err)
		}
	}
}
