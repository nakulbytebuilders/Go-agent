//go:build !windows

package inputcount

import (
	"context"
	"encoding/binary"
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"
)

func TestTally(t *testing.T) {
	var tally Tally
	steps := []struct {
		name         string
		totals       Totals
		keys, clicks int64
	}{
		{"first reading is only a starting point", Totals{Keys: 2000, Clicks: 900}, 0, 0},
		{"presses since the last reading", Totals{Keys: 2032, Clicks: 928}, 32, 28},
		{"nothing pressed", Totals{Keys: 2032, Clicks: 928}, 0, 0},
		{"counting started again", Totals{Keys: 5, Clicks: 1}, 0, 0},
		{"carries on from the new start", Totals{Keys: 9, Clicks: 2}, 4, 1},
	}
	for _, step := range steps {
		keys, clicks := tally.Add(step.totals)
		if keys != step.keys || clicks != step.clicks {
			t.Errorf("%s: got %d keys %d clicks, want %d and %d", step.name, keys, clicks, step.keys, step.clicks)
		}
	}
}

func TestParse(t *testing.T) {
	got, err := Parse("12 3\n")
	if err != nil || got != (Totals{Keys: 12, Clicks: 3}) {
		t.Fatalf("Parse = %+v, %v", got, err)
	}
	if _, err := Parse(""); err == nil {
		t.Fatal("empty input should be an error")
	}
}

// inputEvent builds a struct input_event with a zero timestamp.
func inputEvent(typ, code uint16, value uint32) []byte {
	b := make([]byte, timeSize+tailSize)
	binary.NativeEndian.PutUint16(b[timeSize:], typ)
	binary.NativeEndian.PutUint16(b[timeSize+2:], code)
	binary.NativeEndian.PutUint32(b[timeSize+4:], value)
	return b
}

// The counter reads named pipes standing in for /dev/input devices.
func TestCounterPublishesPresses(t *testing.T) {
	dir := t.TempDir()
	device := filepath.Join(dir, "event0")
	if err := syscall.Mkfifo(device, 0o600); err != nil {
		t.Skipf("cannot make a named pipe: %v", err)
	}

	var events []byte
	for _, e := range [][]byte{
		inputEvent(evKey, 30, 1),      // A pressed
		inputEvent(evKey, 30, 2),      // held: not another press
		inputEvent(evKey, 30, 0),      // released
		inputEvent(evKey, 42, 1),      // Shift pressed
		inputEvent(evKey, btnLeft, 1), // left click
		inputEvent(evKey, btnLeft, 0),
		inputEvent(evKey, btnLeft+1, 1), // right click
		inputEvent(evKey, 0x14a, 1),     // touchpad touched: not a click
		inputEvent(0x02, 0, 5),          // mouse moved
	} {
		events = append(events, e...)
	}

	release := make(chan struct{})
	written := make(chan error, 1)
	go func() {
		w, err := os.OpenFile(device, os.O_WRONLY, 0)
		if err != nil {
			written <- err
			return
		}
		defer w.Close()
		_, err = w.Write(events)
		written <- err
		<-release // a real device stays open
	}()
	defer close(release)

	c := &Counter{
		Devices: filepath.Join(dir, "event*"),
		File:    filepath.Join(dir, "counts"),
		Rescan:  time.Hour,
		Publish: 10 * time.Millisecond,
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- c.Run(ctx) }()

	want := Totals{Keys: 2, Clicks: 2}
	var got Totals
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if got, _ = Read(c.File); got == want {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	cancel()
	if err := <-done; err != nil {
		t.Fatalf("Run: %v", err)
	}
	if err := <-written; err != nil {
		t.Fatalf("writing events: %v", err)
	}
	if got != want {
		t.Fatalf("published %+v, want %+v", got, want)
	}
	info, err := os.Stat(c.File)
	if err != nil {
		t.Fatalf("totals file: %v", err)
	}
	if info.Mode().Perm() != 0o644 {
		t.Fatalf("totals file must be readable by every user, mode is %v", info.Mode().Perm())
	}
}
