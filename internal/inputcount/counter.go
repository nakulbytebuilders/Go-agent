package inputcount

import (
	"context"
	"encoding/binary"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
	"unsafe"
)

// Linux has no way for a desktop program to count input on every desktop
// (Wayland forbids it), so the counting is done by a system service that reads
// the input devices: `agent -input-counter`, installed by the .deb and .rpm.
// The agent of each user only ever sees the totals it publishes.

// Event type and key code ranges from linux/input-event-codes.h.
const (
	evKey    = 0x01
	btnMisc  = 0x100 // codes below this are keyboard keys
	btnLeft  = 0x110 // first mouse button
	btnTask  = 0x117 // last mouse button
	keyDown  = 1     // event value: 0 is a release, 2 a held key repeating
	tailSize = 8     // type, code and value, after the timestamp
)

// timeSize is the size of the struct timeval that starts every input_event.
const timeSize = int(unsafe.Sizeof(syscall.Timeval{}))

// Counter reads every input device and publishes the totals.
type Counter struct {
	Devices string        // glob of the input event devices
	File    string        // where to publish the totals
	Rescan  time.Duration // how often to look for newly plugged in devices
	Publish time.Duration // how often to write the totals

	keys   atomic.Uint64
	clicks atomic.Uint64

	mu     sync.Mutex
	open   map[string]bool
	warned map[string]bool
}

// NewCounter returns the counter the system service runs. Publishing is
// deliberately coarse: every user can read the file, and live updates would
// give away how somebody else is typing.
func NewCounter() *Counter {
	return &Counter{
		Devices: "/dev/input/event*",
		File:    File,
		Rescan:  5 * time.Second,
		Publish: 10 * time.Second,
	}
}

// Run counts until ctx ends.
func (c *Counter) Run(ctx context.Context) error {
	c.open, c.warned = map[string]bool{}, map[string]bool{}

	// Written at once so that agents have a starting point.
	var published Totals
	if err := c.publish(published); err != nil {
		return err
	}
	c.scan()

	rescan := time.NewTicker(c.Rescan)
	defer rescan.Stop()
	publish := time.NewTicker(c.Publish)
	defer publish.Stop()

	for {
		select {
		case <-ctx.Done():
			return nil
		case <-rescan.C:
			c.scan()
		case <-publish.C:
			cur := Totals{Keys: c.keys.Load(), Clicks: c.clicks.Load()}
			if cur == published {
				continue
			}
			if err := c.publish(cur); err != nil {
				return err
			}
			published = cur
		}
	}
}

// scan starts reading every device that is not being read yet.
func (c *Counter) scan() {
	paths, _ := filepath.Glob(c.Devices)
	for _, path := range paths {
		c.mu.Lock()
		reading := c.open[path]
		c.mu.Unlock()
		if reading {
			continue
		}

		f, err := os.Open(path)
		c.mu.Lock()
		if err != nil {
			if !c.warned[path] {
				c.warned[path] = true
				fmt.Fprintf(os.Stderr, "input counter: cannot read %s: %v\n", path, err)
			}
			c.mu.Unlock()
			continue
		}
		c.open[path] = true
		c.mu.Unlock()

		go func() {
			c.read(f) // returns when the device is unplugged
			_ = f.Close()
			c.mu.Lock()
			delete(c.open, path)
			c.mu.Unlock()
		}()
	}
}

// read counts the presses in a stream of struct input_event.
func (c *Counter) read(r io.Reader) {
	event := make([]byte, timeSize+tailSize)
	for {
		if _, err := io.ReadFull(r, event); err != nil {
			return
		}
		tail := event[timeSize:]
		typ := binary.NativeEndian.Uint16(tail)
		code := binary.NativeEndian.Uint16(tail[2:])
		value := binary.NativeEndian.Uint32(tail[4:])
		if typ != evKey || value != keyDown {
			continue
		}
		switch {
		case code < btnMisc:
			c.keys.Add(1)
		case code >= btnLeft && code <= btnTask:
			c.clicks.Add(1)
		}
	}
}

// publish replaces the totals file in one step, readable by every user.
func (c *Counter) publish(t Totals) error {
	tmp := c.File + ".tmp"
	if err := os.WriteFile(tmp, []byte(fmt.Sprintf("%d %d\n", t.Keys, t.Clicks)), 0o644); err != nil {
		return err
	}
	if err := os.Chmod(tmp, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, c.File)
}
