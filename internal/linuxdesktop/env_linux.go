//go:build linux

// Package linuxdesktop finds out what the Linux desktop session is doing:
// the focused window, how long the user has been idle and what is on screen.
// On X11 it uses xdotool/xprintidle. On a KDE Plasma Wayland session, where
// those X11 tools only see XWayland windows, it asks KWin (focused window),
// the compositor's ext-idle-notify protocol (idle) and spectacle (screenshots).
package linuxdesktop

import (
	"os"
	"os/exec"
	"sync"
	"time"
)

const envImportRetry = 10 * time.Second

var envImport struct {
	mu        sync.Mutex
	triedAt   time.Time
	completed bool
}

// ImportSessionEnv fills in desktop-session variables the agent was started
// without. The systemd --user units start at login, often before the desktop
// has exported DISPLAY/WAYLAND_DISPLAY, so the agent's own environment may
// lack them; the desktop does export them to the systemd user manager, which
// is where they are read from. Variables already set are kept. Until the
// session is found, the lookup is retried at most every 10 seconds.
func ImportSessionEnv() {
	envImport.mu.Lock()
	defer envImport.mu.Unlock()

	if envImport.completed {
		return
	}
	if os.Getenv("WAYLAND_DISPLAY") != "" || os.Getenv("DISPLAY") != "" {
		envImport.completed = true
		return
	}
	if !envImport.triedAt.IsZero() && time.Since(envImport.triedAt) < envImportRetry {
		return
	}
	envImport.triedAt = time.Now()

	out, err := exec.Command("systemctl", "--user", "show-environment").Output()
	if err != nil {
		return
	}
	env := parseShowEnvironment(string(out))
	for _, key := range sessionVars {
		if os.Getenv(key) == "" && env[key] != "" {
			_ = os.Setenv(key, env[key])
		}
	}
	envImport.completed = os.Getenv("WAYLAND_DISPLAY") != "" || os.Getenv("DISPLAY") != ""
}

// IsWayland reports whether the desktop session is a Wayland session.
func IsWayland() bool {
	ImportSessionEnv()
	return os.Getenv("WAYLAND_DISPLAY") != "" || os.Getenv("XDG_SESSION_TYPE") == "wayland"
}

// IsKDE reports whether the desktop is KDE Plasma.
func IsKDE() bool {
	ImportSessionEnv()
	return isKDEDesktop(os.Getenv("XDG_CURRENT_DESKTOP")) || os.Getenv("KDE_SESSION_VERSION") != ""
}

// isKDEWayland is where KWin, ext-idle-notify and spectacle take over from the
// X11 tools.
func isKDEWayland() bool {
	return IsWayland() && IsKDE()
}
