//go:build !linux

package screenshot

import "image"

// platformCapture handles no desktop outside Linux: CaptureScreen's own
// capture works there.
func platformCapture() (image.Image, bool, error) {
	return nil, false, nil
}
