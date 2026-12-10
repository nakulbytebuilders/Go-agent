//go:build !linux && !darwin

package screenshot

import "image"

// platformCapture handles nothing on the remaining platforms (Windows):
// CaptureScreen's own capture works there.
func platformCapture() (image.Image, bool, error) {
	return nil, false, nil
}
