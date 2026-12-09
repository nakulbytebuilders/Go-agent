//go:build linux

package linuxdesktop

import (
	"errors"
	"fmt"
	"log/slog"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	// idleNotifyTimeout is how long without input before the compositor says
	// "idled". It is also the resolution of the idle time reported.
	idleNotifyTimeout = time.Second
	// idleRetry spaces out reconnects after the compositor connection fails.
	idleRetry = 30 * time.Second
)

type waylandIdleWatcher struct {
	mu        sync.Mutex
	running   bool
	failedAt  time.Time
	unsupport bool
	state     idleState
}

var waylandIdle = waylandIdleWatcher{state: idleState{timeout: idleNotifyTimeout}}

// IdleTime returns how long the user has been idle: the time since the last
// key press, click or mouse movement. On GNOME Wayland it comes from Mutter's
// IdleMonitor (GNOME has no ext-idle-notify), on other Wayland desktops from
// the compositor's ext-idle-notify protocol, elsewhere from xprintidle. ok is
// false when none can tell, and the caller should then treat the user as
// active.
func IdleTime() (time.Duration, bool) {
	if IsWayland() {
		if IsGNOME() {
			if d, ok := mutterIdleTime(); ok {
				return d, true
			}
		}
		return waylandIdleTime()
	}
	return xprintidle()
}

func waylandIdleTime() (time.Duration, bool) {
	w := &waylandIdle
	w.mu.Lock()
	if !w.running && !w.unsupport && (w.failedAt.IsZero() || time.Since(w.failedAt) > idleRetry) {
		w.running = true
		go runWaylandIdle()
	}
	w.mu.Unlock()

	return w.state.idleFor(time.Now())
}

func runWaylandIdle() {
	w := &waylandIdle
	err := watchWaylandIdle()

	w.state.setActive(false)
	w.mu.Lock()
	w.running = false
	w.failedAt = time.Now()
	if errors.Is(err, errNoIdleNotifier) {
		// Asking again will not change the answer.
		w.unsupport = true
	}
	w.mu.Unlock()
	slog.Default().Warn("Wayland idle tracking stopped", "error", err)
}

func watchWaylandIdle() error {
	conn, err := net.Dial("unix", waylandSocket())
	if err != nil {
		return fmt.Errorf("connect to the Wayland compositor: %w", err)
	}
	defer conn.Close()

	s := &waylandIdle.state
	return watchIdle(conn, idleNotifyTimeout,
		func() { s.setActive(true) },
		func(idle bool) { s.change(idle, time.Now()) })
}

// waylandSocket is the compositor socket named by WAYLAND_DISPLAY (relative
// to XDG_RUNTIME_DIR unless absolute), "wayland-0" by default.
func waylandSocket() string {
	name := os.Getenv("WAYLAND_DISPLAY")
	if name == "" {
		name = "wayland-0"
	}
	if filepath.IsAbs(name) {
		return name
	}
	return filepath.Join(runtimeDir(), name)
}

// xprintidle asks X11 how long the user has been idle (xprintidle prints
// milliseconds).
func xprintidle() (time.Duration, bool) {
	out, err := exec.Command("xprintidle").Output()
	if err != nil {
		return 0, false
	}
	ms, err := strconv.ParseInt(strings.TrimSpace(string(out)), 10, 64)
	if err != nil {
		return 0, false
	}
	return time.Duration(ms) * time.Millisecond, true
}
