//go:build linux

package screenshot

import (
	"image"

	"github.com/monitoring-agent/agent/internal/linuxdesktop"
)

func platformCapture() (image.Image, bool, error) {
	return linuxdesktop.CaptureScreen()
}
