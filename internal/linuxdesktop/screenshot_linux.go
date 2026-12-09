//go:build linux

package linuxdesktop

import (
	"context"
	"errors"
	"fmt"
	"image"
	"image/png"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

const spectacleTimeout = 20 * time.Second

// CaptureScreen takes a screenshot where the X11 capture used elsewhere
// cannot: on KDE Plasma Wayland it runs spectacle in background mode, which
// KWin allows to capture without asking; on any other Wayland desktop (GNOME)
// it asks xdg-desktop-portal. handled is false on X11, and the caller should
// capture as before.
func CaptureScreen() (img image.Image, handled bool, err error) {
	if !IsWayland() {
		return nil, false, nil
	}
	if IsKDE() {
		img, err = captureSpectacle()
		return img, true, err
	}
	img, err = capturePortal()
	return img, true, err
}

func captureSpectacle() (image.Image, error) {
	if _, err := exec.LookPath("spectacle"); err != nil {
		return nil, errors.New("spectacle is not installed (needed for screenshots on KDE Wayland)")
	}

	// A fresh directory, so spectacle never finds a file it would rename
	// around instead of overwriting.
	dir, err := os.MkdirTemp(runtimeDir(), "winsentinel-shot-")
	if err != nil {
		return nil, fmt.Errorf("create screenshot temp dir: %w", err)
	}
	defer os.RemoveAll(dir)
	path := filepath.Join(dir, "screen.png")

	ctx, cancel := context.WithTimeout(context.Background(), spectacleTimeout)
	defer cancel()
	out, err := exec.CommandContext(ctx, "spectacle", "--background", "--nonotify", "--fullscreen", "--output", path).CombinedOutput()
	if err != nil {
		return nil, fmt.Errorf("spectacle failed: %w: %s", err, strings.TrimSpace(string(out)))
	}

	f, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("spectacle wrote no screenshot: %w: %s", err, strings.TrimSpace(string(out)))
	}
	defer f.Close()
	img, err := png.Decode(f)
	if err != nil {
		return nil, fmt.Errorf("decode spectacle screenshot: %w", err)
	}
	return img, nil
}
