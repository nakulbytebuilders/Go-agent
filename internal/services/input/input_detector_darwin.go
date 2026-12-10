//go:build darwin

package input

import (
	"context"
	"log/slog"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/monitoring-agent/agent/internal/inputcount"
)

// InputSnapshot mirrors the Windows snapshot shape. Keypresses and MouseClicks
// come from the totals macOS keeps for the login session (see countsScript),
// IdleTimeSec from IOHIDSystem. MouseMoveDist stays 0.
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

// NativeInputTracker shells out to `ioreg` for idle time and to `osascript`
// for the press totals. Both are external processes, so real sampling is
// throttled (the caller ticks every 100ms; spawning a process that often would
// be wasteful).
type NativeInputTracker struct {
	mu          sync.Mutex
	lastSample  time.Time
	lastIdleSec int64
	lastInput   time.Time

	lastCount   time.Time
	tally       inputcount.Tally
	countFailed bool
}

const (
	darwinSampleThrottle = 500 * time.Millisecond
	darwinCountThrottle  = 5 * time.Second
)

// countsScript prints "keys clicks": how many keys and mouse buttons have been
// pressed in this login session. macOS needs no permission for these totals
// and they do not say which keys they were.
const countsScript = `ObjC.import('CoreGraphics');
ObjC.bindFunction('CGEventSourceCounterForEventType', ['unsigned int', ['int', 'unsigned int']]);
// 1 is kCGEventSourceStateHIDSystemState: input from the hardware.
const count = type => $.CGEventSourceCounterForEventType(1, type);
// Event types: 10 is key down; 1, 3 and 25 are left, right and other button down.
count(10) + ' ' + (count(1) + count(3) + count(25));`

// readInputTotals is a variable so that tests can stand in for macOS.
var readInputTotals = func() (inputcount.Totals, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "/usr/bin/osascript", "-l", "JavaScript", "-e", countsScript).Output()
	if err != nil {
		return inputcount.Totals{}, err
	}
	return inputcount.Parse(string(out))
}

func newNativeInputTracker() *NativeInputTracker {
	return &NativeInputTracker{}
}

func (t *NativeInputTracker) Sample() InputSnapshot {
	t.mu.Lock()
	defer t.mu.Unlock()

	now := time.Now()
	if !t.lastSample.IsZero() && now.Sub(t.lastSample) < darwinSampleThrottle {
		return InputSnapshot{IdleTimeSec: t.lastIdleSec, LastInput: t.lastInput}
	}
	t.lastSample = now
	t.lastIdleSec = idleTimeSec()
	// Round(0) drops the monotonic reading so sleep shows up as a wall-clock gap.
	t.lastInput = now.Round(0).Add(-time.Duration(t.lastIdleSec) * time.Second)

	snap := InputSnapshot{IdleTimeSec: t.lastIdleSec, LastInput: t.lastInput}
	if t.lastCount.IsZero() || now.Sub(t.lastCount) >= darwinCountThrottle {
		t.lastCount = now
		if totals, err := readInputTotals(); err == nil {
			snap.Keypresses, snap.MouseClicks = t.tally.Add(totals)
		} else if !t.countFailed {
			t.countFailed = true
			slog.Warn("Cannot read key and click counts", "error", err)
		}
	}
	return snap
}

// idleTimeSec reads HIDIdleTime (nanoseconds since last user input, reset by
// both keyboard and mouse activity) from the IOHIDSystem service via ioreg.
func idleTimeSec() int64 {
	out, err := exec.Command("ioreg", "-c", "IOHIDSystem").Output()
	if err != nil {
		return 0
	}
	for _, line := range strings.Split(string(out), "\n") {
		idx := strings.Index(line, "\"HIDIdleTime\" = ")
		if idx == -1 {
			continue
		}
		valStr := strings.TrimSpace(line[idx+len("\"HIDIdleTime\" = "):])
		nanos, err := strconv.ParseUint(valStr, 10, 64)
		if err != nil {
			return 0
		}
		return int64(nanos / 1_000_000_000)
	}
	return 0
}
