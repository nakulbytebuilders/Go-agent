//go:build linux

package linuxdesktop

import (
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"strings"
)

// FocusedWindow returns the window that has keyboard focus. On KDE Plasma
// Wayland it asks KWin, on GNOME Wayland the WinSentinel Shell extension;
// otherwise, or until those answer, it uses xdotool, which on X11 sees every
// window (and on Wayland only XWayland ones). ok is false when no focused
// window can be found.
func FocusedWindow() (Window, bool) {
	if isKDEWayland() {
		if w, ok := kwinActiveWindow(); ok {
			return w, true
		}
	} else if isGNOMEWayland() {
		if w, answered := gnomeActiveWindow(); answered {
			return w, w.PID > 0 || w.Title != ""
		}
	}
	return xdotoolWindow()
}

func xdotoolWindow() (Window, bool) {
	out, err := exec.Command("xdotool", "getactivewindow").Output()
	if err != nil {
		return Window{}, false
	}
	winID := strings.TrimSpace(string(out))
	if winID == "" {
		return Window{}, false
	}

	var w Window
	if out, err := exec.Command("xdotool", "getwindowname", winID).Output(); err == nil {
		w.Title = strings.TrimSpace(string(out))
	}
	if out, err := exec.Command("xdotool", "getwindowpid", winID).Output(); err == nil {
		w.PID, _ = strconv.Atoi(strings.TrimSpace(string(out)))
	}
	return w, true
}

// ProcessName is the process's comm name from procfs ("" if unknown).
func ProcessName(pid int) string {
	if pid <= 0 {
		return ""
	}
	data, err := os.ReadFile(fmt.Sprintf("/proc/%d/comm", pid))
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(data))
}

// MouseLocation returns the pointer position via xdotool. On Wayland the
// pointer position is not available to clients (xdotool would only see it over
// XWayland windows), so ok is false there.
func MouseLocation() (x, y float64, ok bool) {
	if IsWayland() {
		return 0, 0, false
	}
	out, err := exec.Command("xdotool", "getmouselocation", "--shell").Output()
	if err != nil {
		return 0, 0, false
	}
	for _, line := range strings.Split(string(out), "\n") {
		line = strings.TrimSpace(line)
		if v, found := strings.CutPrefix(line, "X="); found {
			x, _ = strconv.ParseFloat(v, 64)
		} else if v, found := strings.CutPrefix(line, "Y="); found {
			y, _ = strconv.ParseFloat(v, 64)
		}
	}
	return x, y, true
}
