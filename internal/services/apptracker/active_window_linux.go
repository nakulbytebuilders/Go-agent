//go:build linux

package apptracker

import "github.com/monitoring-agent/agent/internal/linuxdesktop"

type ActiveWindowInfo struct {
	AppName     string
	WindowTitle string
	PID         int32
}

// getActiveWindowInfo reads the focused window: from KWin on KDE Plasma
// Wayland, via xdotool otherwise (see linuxdesktop.FocusedWindow). When none
// can be found it reports "System".
func getActiveWindowInfo() (ActiveWindowInfo, error) {
	w, ok := linuxdesktop.FocusedWindow()
	if !ok {
		return ActiveWindowInfo{AppName: "System", WindowTitle: "Desktop / Idle", PID: 0}, nil
	}

	appName := linuxdesktop.ProcessName(w.PID)
	if appName == "" {
		appName = w.ResourceClass
	}
	if appName == "" {
		appName = "Unknown"
	}
	title := w.Title
	if title == "" {
		title = appName
	}

	return ActiveWindowInfo{AppName: appName, WindowTitle: title, PID: int32(w.PID)}, nil
}
