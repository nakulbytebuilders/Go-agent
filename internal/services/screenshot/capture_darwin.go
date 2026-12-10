//go:build darwin

package screenshot

import (
	"context"
	"fmt"
	"image"
	"image/png"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

// screencaptureBin is the capture tool every Mac ships with. It is a variable
// so tests can stand in for it.
var screencaptureBin = "/usr/sbin/screencapture"

// platformCapture takes the main display with macOS's own screencapture tool:
// the capture CaptureScreen would otherwise use needs cgo, which the Mac build
// does not have.
//
// It always reports handled, so a failed capture is an error and never becomes
// the placeholder image.
func platformCapture() (image.Image, bool, error) {
	img, err := captureWithTool()
	return img, true, err
}

func captureWithTool() (image.Image, error) {
	dir, err := os.MkdirTemp("", "winsentinel-shot-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(dir)
	path := filepath.Join(dir, "screen.png")

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	// -x: no shutter sound, -m: main display only
	out, err := exec.CommandContext(ctx, screencaptureBin, "-x", "-m", "-t", "png", path).CombinedOutput()
	if err != nil {
		return nil, captureError(err, out)
	}

	f, err := os.Open(path)
	if err != nil {
		return nil, captureError(err, out)
	}
	defer f.Close()

	return png.Decode(f)
}

func captureError(err error, out []byte) error {
	return fmt.Errorf("screencapture failed (allow the agent under System Settings > Privacy & Security > Screen Recording): %w %s",
		err, strings.TrimSpace(string(out)))
}
