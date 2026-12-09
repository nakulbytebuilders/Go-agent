//go:build linux

package linuxdesktop

import (
	"bytes"
	"context"
	"embed"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/godbus/dbus/v5"
)

// On GNOME Wayland only GNOME Shell knows the focused window, and it offers
// no API for it. The agent carries a small Shell extension (gnome-extension/)
// that answers over D-Bus, installs it into the user's extension folder and
// enables it. GNOME loads a newly installed extension at the next login, so
// until then the agent falls back to xdotool, which sees XWayland windows only.
//
// Idle time comes from Mutter's IdleMonitor, which any session client may ask.

const (
	gnomeExtensionUUID = "winsentinel@winsentinel.local"

	gnomeShellBus     = "org.gnome.Shell"
	gnomeWindowPath   = "/com/winsentinel/ActiveWindow"
	gnomeWindowMethod = "com.winsentinel.ActiveWindow.Get"

	mutterIdleBus    = "org.gnome.Mutter.IdleMonitor"
	mutterIdlePath   = "/org/gnome/Mutter/IdleMonitor/Core"
	mutterIdleMethod = "org.gnome.Mutter.IdleMonitor.GetIdletime"

	gnomeCallTimeout = 2 * time.Second
)

//go:embed gnome-extension
var gnomeExtensionFS embed.FS

var gnomeSetup sync.Once

// IsGNOME reports whether the desktop is GNOME (Ubuntu's default desktop
// reports "ubuntu:GNOME").
func IsGNOME() bool {
	ImportSessionEnv()
	return isGNOMEDesktop(os.Getenv("XDG_CURRENT_DESKTOP"))
}

func isGNOMEWayland() bool {
	return IsWayland() && IsGNOME()
}

// gnomeActiveWindow asks the WinSentinel Shell extension for the focused
// window. answered is false when the extension is not loaded (yet).
func gnomeActiveWindow() (w Window, answered bool) {
	gnomeSetup.Do(func() {
		if err := ensureGnomeExtension(); err != nil {
			slog.Default().Warn("Could not set up the GNOME Shell extension; active-window tracking is limited to XWayland apps", "error", err)
		}
	})

	conn, err := dbus.SessionBus()
	if err != nil {
		return Window{}, false
	}
	ctx, cancel := context.WithTimeout(context.Background(), gnomeCallTimeout)
	defer cancel()

	var title, wmClass string
	var pid uint32
	call := conn.Object(gnomeShellBus, gnomeWindowPath).CallWithContext(ctx, gnomeWindowMethod, 0)
	if err := call.Store(&title, &pid, &wmClass); err != nil {
		return Window{}, false
	}
	return Window{Title: title, PID: int(pid), ResourceClass: wmClass}, true
}

// mutterIdleTime asks GNOME's compositor how long the user has been idle.
func mutterIdleTime() (time.Duration, bool) {
	conn, err := dbus.SessionBus()
	if err != nil {
		return 0, false
	}
	ctx, cancel := context.WithTimeout(context.Background(), gnomeCallTimeout)
	defer cancel()

	var ms uint64
	call := conn.Object(mutterIdleBus, mutterIdlePath).CallWithContext(ctx, mutterIdleMethod, 0)
	if err := call.Store(&ms); err != nil {
		return 0, false
	}
	return time.Duration(ms) * time.Millisecond, true
}

// ensureGnomeExtension writes the extension matching this GNOME Shell into
// ~/.local/share/gnome-shell/extensions and adds it to the enabled list.
func ensureGnomeExtension() error {
	variant := "esm"
	if major := gnomeShellMajor(); major > 0 && major < 45 {
		variant = "legacy"
	}

	home, err := os.UserHomeDir()
	if err != nil {
		return fmt.Errorf("find home directory: %w", err)
	}
	dir := filepath.Join(home, ".local", "share", "gnome-shell", "extensions", gnomeExtensionUUID)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("create extension directory: %w", err)
	}
	for _, name := range []string{"metadata.json", "extension.js"} {
		data, err := gnomeExtensionFS.ReadFile("gnome-extension/" + variant + "/" + name)
		if err != nil {
			return fmt.Errorf("read embedded %s: %w", name, err)
		}
		path := filepath.Join(dir, name)
		if current, err := os.ReadFile(path); err == nil && bytes.Equal(current, data) {
			continue
		}
		if err := os.WriteFile(path, data, 0o644); err != nil {
			return fmt.Errorf("write %s: %w", path, err)
		}
	}

	if err := gsettingsListEdit("enabled-extensions", func(list []string) []string {
		return appendMissing(list, gnomeExtensionUUID)
	}); err != nil {
		return err
	}
	if err := gsettingsListEdit("disabled-extensions", func(list []string) []string {
		return without(list, gnomeExtensionUUID)
	}); err != nil {
		return err
	}
	// Loads it now if GNOME Shell already knows the extension (after the
	// first re-login, or an X11 session); harmless when it does not yet.
	_ = exec.Command("gnome-extensions", "enable", gnomeExtensionUUID).Run()

	slog.Default().Info("GNOME Shell extension installed and enabled", "uuid", gnomeExtensionUUID, "variant", variant)
	return nil
}

// gsettingsListEdit rewrites one of org.gnome.shell's string-list keys, and
// only writes when the edit changes it.
func gsettingsListEdit(key string, edit func([]string) []string) error {
	out, err := exec.Command("gsettings", "get", "org.gnome.shell", key).Output()
	if err != nil {
		return fmt.Errorf("read org.gnome.shell %s: %w", key, err)
	}
	before := parseGVariantStringList(string(out))
	after := edit(append([]string(nil), before...))
	if strings.Join(before, "\n") == strings.Join(after, "\n") {
		return nil
	}
	if out, err := exec.Command("gsettings", "set", "org.gnome.shell", key, formatGVariantStringList(after)).CombinedOutput(); err != nil {
		return fmt.Errorf("write org.gnome.shell %s: %w: %s", key, err, strings.TrimSpace(string(out)))
	}
	return nil
}

var gnomeShellVersion = regexp.MustCompile(`(\d+)`)

// gnomeShellMajor is GNOME Shell's major version (0 if unknown).
func gnomeShellMajor() int {
	out, err := exec.Command("gnome-shell", "--version").Output()
	if err != nil {
		return 0
	}
	m := gnomeShellVersion.FindString(string(out))
	n, _ := strconv.Atoi(m)
	return n
}
