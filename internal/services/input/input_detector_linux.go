//go:build linux

package input

import (
	"log/slog"
	"math"
	"sync"
	"time"

	"github.com/monitoring-agent/agent/internal/inputcount"
	"github.com/monitoring-agent/agent/internal/linuxdesktop"
)

// InputSnapshot mirrors the Windows snapshot shape. Keypresses and MouseClicks
// come from the totals of the input counter service the .deb and .rpm install
// (see internal/inputcount); without it, as after the zip install, they stay 0.
// Idle time (xprintidle on X11, the compositor's ext-idle-notify on Wayland)
// and mouse movement distance (X11 only) come from the desktop.
//
// LastInput is derived from the idle counter, which any input (including mouse
// movement) resets.
type InputSnapshot struct {
	Keypresses    int64
	MouseClicks   int64
	MouseMoveDist float64
	IdleTimeSec   int64
	LastInput     time.Time
}

// NativeInputTracker polls xdotool/xprintidle. Both are external processes,
// so real sampling is throttled internally (the caller ticks every 100ms;
// spawning a process that often would be wasteful) while still satisfying
// the same Sample() contract as the Windows implementation.
type NativeInputTracker struct {
	mu           sync.Mutex
	lastX, lastY float64
	hasLastPos   bool
	lastSample   time.Time
	lastIdleSec  int64
	lastInput    time.Time
	tally        inputcount.Tally

	log         *slog.Logger
	counterSeen bool // whether counterOK has been logged yet
	counterOK   bool
}

const linuxSampleThrottle = 500 * time.Millisecond

func newNativeInputTracker() *NativeInputTracker {
	return &NativeInputTracker{}
}

func (t *NativeInputTracker) Sample() InputSnapshot {
	t.mu.Lock()
	defer t.mu.Unlock()

	now := time.Now()
	if !t.lastSample.IsZero() && now.Sub(t.lastSample) < linuxSampleThrottle {
		// Too soon since the last real sample: report no new movement but
		// keep returning the last known idle time so callers still see it.
		return InputSnapshot{IdleTimeSec: t.lastIdleSec, LastInput: t.lastInput}
	}
	t.lastSample = now

	var moveDist float64
	if x, y, ok := linuxdesktop.MouseLocation(); ok {
		if t.hasLastPos {
			dx := x - t.lastX
			dy := y - t.lastY
			moveDist = math.Sqrt(dx*dx + dy*dy)
		}
		t.lastX, t.lastY = x, y
		t.hasLastPos = true
	}

	t.lastIdleSec = idleTimeSec()
	// Round(0) drops the monotonic reading so sleep shows up as a wall-clock gap.
	t.lastInput = now.Round(0).Add(-time.Duration(t.lastIdleSec) * time.Second)

	var keys, clicks int64
	totals, err := inputcount.Read(inputcount.File)
	if err == nil {
		keys, clicks = t.tally.Add(totals)
	}
	t.noteCounter(err)

	return InputSnapshot{
		Keypresses:    keys,
		MouseClicks:   clicks,
		MouseMoveDist: moveDist,
		IdleTimeSec:   t.lastIdleSec,
		LastInput:     t.lastInput,
	}
}

func (t *NativeInputTracker) setLogger(log *slog.Logger) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.log = log
}

// noteCounter logs when the counter's totals stop or start being readable,
// once per change, so agent.log says why keys and clicks are 0. The file goes
// away with its service (RuntimeDirectory), so unreadable means not running.
func (t *NativeInputTracker) noteCounter(err error) {
	ok := err == nil
	if t.log == nil || (t.counterSeen && t.counterOK == ok) {
		return
	}
	t.counterSeen, t.counterOK = true, ok
	if ok {
		t.log.Info("Counting keys and clicks from the input counter service", "file", inputcount.File)
		return
	}
	t.log.Warn("Keys and clicks will be reported as 0: the input counter service (winsentinel-input.service) is not running. Install the agent from the .deb or .rpm package, or run: sudo systemctl enable --now winsentinel-input.service",
		"file", inputcount.File, "error", err)
}

// idleTimeSec is how long the user has been idle, in whole seconds. When the
// desktop cannot tell (xprintidle missing, a compositor without
// ext-idle-notify) it is 0: never idle, rather than failing.
func idleTimeSec() int64 {
	d, ok := linuxdesktop.IdleTime()
	if !ok {
		return 0
	}
	return int64(d / time.Second)
}
