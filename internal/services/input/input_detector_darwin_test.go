//go:build darwin

package input

import (
	"testing"
	"time"

	"github.com/monitoring-agent/agent/internal/inputcount"
)

func TestDarwinSampleReportsPresses(t *testing.T) {
	totals := inputcount.Totals{Keys: 100, Clicks: 40}
	orig := readInputTotals
	t.Cleanup(func() { readInputTotals = orig })
	readInputTotals = func() (inputcount.Totals, error) { return totals, nil }

	tracker := newNativeInputTracker()
	if first := tracker.Sample(); first.Keypresses != 0 || first.MouseClicks != 0 {
		t.Fatalf("presses from before the agent started must not be reported: %+v", first)
	}

	totals = inputcount.Totals{Keys: 117, Clicks: 45}
	tracker.lastSample, tracker.lastCount = time.Time{}, time.Time{} // throttles have passed
	if second := tracker.Sample(); second.Keypresses != 17 || second.MouseClicks != 5 {
		t.Fatalf("got %d keys %d clicks, want 17 and 5", second.Keypresses, second.MouseClicks)
	}

	if third := tracker.Sample(); third.Keypresses != 0 || third.MouseClicks != 0 {
		t.Fatalf("a throttled sample repeated presses: %+v", third)
	}
}

// The script itself, against the real macOS.
func TestDarwinReadInputTotals(t *testing.T) {
	totals, err := readInputTotals()
	if err != nil {
		t.Fatalf("reading the macOS press totals: %v", err)
	}
	t.Logf("keys=%d clicks=%d", totals.Keys, totals.Clicks)
}
