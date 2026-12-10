// Package inputcount counts key presses and mouse button presses: how many
// there were, never which keys.
package inputcount

import (
	"fmt"
	"os"
)

// File is where the Linux counter service (see Counter) publishes its totals.
const File = "/run/winsentinel/input-counts"

// Totals is how many presses have been seen since counting began.
type Totals struct {
	Keys   uint64
	Clicks uint64
}

// Parse reads totals written as "keys clicks".
func Parse(s string) (Totals, error) {
	var t Totals
	if _, err := fmt.Sscan(s, &t.Keys, &t.Clicks); err != nil {
		return Totals{}, fmt.Errorf("unreadable input counts %q: %w", s, err)
	}
	return t, nil
}

// Read returns the totals published at path.
func Read(path string) (Totals, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return Totals{}, err
	}
	return Parse(string(data))
}

// Tally turns successive totals into what happened between them.
type Tally struct {
	prev Totals
	have bool
}

// Add returns the presses since the previous call. The first call, and a total
// that went down (counting started again), only set a new starting point.
func (t *Tally) Add(cur Totals) (keys, clicks int64) {
	if t.have {
		if cur.Keys >= t.prev.Keys {
			keys = int64(cur.Keys - t.prev.Keys)
		}
		if cur.Clicks >= t.prev.Clicks {
			clicks = int64(cur.Clicks - t.prev.Clicks)
		}
	}
	t.prev, t.have = cur, true
	return keys, clicks
}
