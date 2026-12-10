//go:build darwin

package screenshot

import (
	"image"
	"image/png"
	"os"
	"path/filepath"
	"testing"
)

// fakeScreencapture points screencaptureBin at a shell script for one test, so
// the test never captures the real screen or asks for permission.
func fakeScreencapture(t *testing.T, script string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "screencapture")
	if err := os.WriteFile(path, []byte("#!/bin/sh\n"+script+"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	old := screencaptureBin
	screencaptureBin = path
	t.Cleanup(func() { screencaptureBin = old })
}

func TestCaptureScreenReturnsTheCapturedImage(t *testing.T) {
	sample := filepath.Join(t.TempDir(), "sample.png")
	f, err := os.Create(sample)
	if err != nil {
		t.Fatal(err)
	}
	if err := png.Encode(f, image.NewRGBA(image.Rect(0, 0, 40, 30))); err != nil {
		t.Fatal(err)
	}
	f.Close()
	// The output file is the last argument.
	fakeScreencapture(t, `for out; do :; done; cp "`+sample+`" "$out"`)

	_, w, h, err := CaptureScreen()
	if err != nil || w != 40 || h != 30 {
		t.Fatalf("got %dx%d, err %v; want 40x30", w, h, err)
	}
}

func TestCaptureScreenFailureIsNotAPlaceholder(t *testing.T) {
	fakeScreencapture(t, `echo "could not create image from display" >&2; exit 1`)

	img, _, _, err := CaptureScreen()
	if err == nil || img != nil {
		t.Fatalf("got image %v, err %v; want only an error", img != nil, err)
	}
}
