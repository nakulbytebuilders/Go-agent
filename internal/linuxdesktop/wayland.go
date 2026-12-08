package linuxdesktop

// A minimal Wayland client: just enough of the wire protocol to ask the
// compositor for ext-idle-notify-v1 notifications. Wayland has no call that
// returns "seconds since the last input" (what xprintidle reads from X11), but
// a compositor that implements ext-idle-notify tells a client when the user has
// been inactive for a given time and when input resumes, which gives the same
// number.
//
// Only the requests and events used here are implemented. None of them carry
// file descriptors, so a plain stream is enough.
//
// This file has no build tag so its tests run on any platform; only dialing
// the compositor's socket is Linux-specific (idle_linux.go).

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"sync"
	"time"
)

const (
	wlDisplayID = 1

	// wl_display
	wlDisplaySync        = 0
	wlDisplayGetRegistry = 1
	wlDisplayEventError  = 0

	// wl_registry
	wlRegistryBind        = 0
	wlRegistryEventGlobal = 0

	// wl_callback
	wlCallbackEventDone = 0

	// ext_idle_notifier_v1
	extIdleNotifierGetIdleNotification      = 1
	extIdleNotifierGetInputIdleNotification = 2 // since version 2

	// ext_idle_notification_v1
	extIdleNotificationEventIdled   = 0
	extIdleNotificationEventResumed = 1

	idleNotifierInterface = "ext_idle_notifier_v1"
	seatInterface         = "wl_seat"
)

// errNoIdleNotifier means the compositor does not implement ext-idle-notify.
var errNoIdleNotifier = errors.New("compositor does not support ext_idle_notifier_v1")

var wlEndian = binary.NativeEndian

// wlArgs builds the argument part of a Wayland message.
type wlArgs []byte

func (a wlArgs) uint(v uint32) wlArgs {
	return wlEndian.AppendUint32(a, v)
}

// str encodes a string: its length including the terminating NUL, the bytes,
// the NUL, then padding to a 4-byte boundary.
func (a wlArgs) str(s string) wlArgs {
	a = a.uint(uint32(len(s) + 1))
	a = append(a, s...)
	a = append(a, 0)
	for len(a)%4 != 0 {
		a = append(a, 0)
	}
	return a
}

// encodeMessage frames a request: object id, then size<<16 | opcode, then the
// arguments.
func encodeMessage(objectID uint32, opcode uint16, args wlArgs) []byte {
	size := 8 + len(args)
	msg := make([]byte, 0, size)
	msg = wlEndian.AppendUint32(msg, objectID)
	msg = wlEndian.AppendUint32(msg, uint32(size)<<16|uint32(opcode))
	return append(msg, args...)
}

type wlEvent struct {
	objectID uint32
	opcode   uint16
	args     []byte
}

func readEvent(r io.Reader) (wlEvent, error) {
	var header [8]byte
	if _, err := io.ReadFull(r, header[:]); err != nil {
		return wlEvent{}, err
	}
	objectID := wlEndian.Uint32(header[0:4])
	word := wlEndian.Uint32(header[4:8])
	size := int(word >> 16)
	if size < 8 {
		return wlEvent{}, fmt.Errorf("wayland: bad message size %d", size)
	}
	args := make([]byte, size-8)
	if _, err := io.ReadFull(r, args); err != nil {
		return wlEvent{}, err
	}
	return wlEvent{objectID: objectID, opcode: uint16(word & 0xffff), args: args}, nil
}

// argReader decodes event arguments in order.
type argReader struct {
	b   []byte
	err error
}

func (r *argReader) uint() uint32 {
	if r.err != nil {
		return 0
	}
	if len(r.b) < 4 {
		r.err = errors.New("wayland: truncated event")
		return 0
	}
	v := wlEndian.Uint32(r.b)
	r.b = r.b[4:]
	return v
}

func (r *argReader) str() string {
	n := int(r.uint())
	if r.err != nil {
		return ""
	}
	padded := (n + 3) &^ 3
	if n == 0 || len(r.b) < padded {
		if n != 0 {
			r.err = errors.New("wayland: truncated string")
		}
		return ""
	}
	s := string(r.b[:n-1]) // drop the NUL
	r.b = r.b[padded:]
	return s
}

// wlClient talks to a compositor over conn and hands out object ids.
type wlClient struct {
	conn   io.ReadWriter
	nextID uint32
}

func newWLClient(conn io.ReadWriter) *wlClient {
	return &wlClient{conn: conn, nextID: wlDisplayID + 1}
}

func (c *wlClient) newID() uint32 {
	id := c.nextID
	c.nextID++
	return id
}

func (c *wlClient) send(objectID uint32, opcode uint16, args wlArgs) error {
	_, err := c.conn.Write(encodeMessage(objectID, opcode, args))
	return err
}

// displayError turns a wl_display.error event into a Go error.
func displayError(ev wlEvent) error {
	r := argReader{b: ev.args}
	object := r.uint()
	code := r.uint()
	message := r.str()
	return fmt.Errorf("wayland: protocol error on object %d (code %d): %s", object, code, message)
}

type wlGlobal struct {
	name    uint32
	version uint32
}

// watchIdle asks the compositor to report when the user has been inactive for
// timeout, then calls onChange(true) at each "idled" and onChange(false) at
// each "resumed" until the connection fails. ready is called once the
// notification has been set up. It returns errNoIdleNotifier straight away if
// the compositor does not implement ext-idle-notify.
func watchIdle(conn io.ReadWriter, timeout time.Duration, ready func(), onChange func(idle bool)) error {
	c := newWLClient(conn)

	registry := c.newID()
	if err := c.send(wlDisplayID, wlDisplayGetRegistry, wlArgs{}.uint(registry)); err != nil {
		return err
	}
	// The sync callback fires after every global has been announced.
	syncDone := c.newID()
	if err := c.send(wlDisplayID, wlDisplaySync, wlArgs{}.uint(syncDone)); err != nil {
		return err
	}

	var notifier, seat *wlGlobal
	for {
		ev, err := readEvent(conn)
		if err != nil {
			return err
		}
		if ev.objectID == wlDisplayID && ev.opcode == wlDisplayEventError {
			return displayError(ev)
		}
		if ev.objectID == registry && ev.opcode == wlRegistryEventGlobal {
			r := argReader{b: ev.args}
			g := wlGlobal{name: r.uint()}
			iface := r.str()
			g.version = r.uint()
			if r.err != nil {
				return r.err
			}
			switch {
			case iface == idleNotifierInterface && notifier == nil:
				notifier = &g
			case iface == seatInterface && seat == nil:
				seat = &g
			}
			continue
		}
		if ev.objectID == syncDone && ev.opcode == wlCallbackEventDone {
			break
		}
	}

	if notifier == nil {
		return errNoIdleNotifier
	}
	if seat == nil {
		return errors.New("wayland: compositor announced no wl_seat")
	}

	bind := func(g *wlGlobal, iface string, version uint32) (uint32, error) {
		id := c.newID()
		args := wlArgs{}.uint(g.name).str(iface).uint(version).uint(id)
		return id, c.send(registry, wlRegistryBind, args)
	}

	seatID, err := bind(seat, seatInterface, 1)
	if err != nil {
		return err
	}
	notifierVersion := min(notifier.version, 2)
	notifierID, err := bind(notifier, idleNotifierInterface, notifierVersion)
	if err != nil {
		return err
	}

	// Version 2 adds an input-only notification, which is what idle means
	// here: a playing video holds an idle inhibitor, but the person watching
	// it has still not touched the keyboard or mouse.
	request := uint16(extIdleNotifierGetIdleNotification)
	if notifierVersion >= 2 {
		request = extIdleNotifierGetInputIdleNotification
	}
	notification := c.newID()
	args := wlArgs{}.uint(notification).uint(uint32(timeout / time.Millisecond)).uint(seatID)
	if err := c.send(notifierID, request, args); err != nil {
		return err
	}
	if ready != nil {
		ready()
	}

	for {
		ev, err := readEvent(conn)
		if err != nil {
			return err
		}
		switch {
		case ev.objectID == wlDisplayID && ev.opcode == wlDisplayEventError:
			return displayError(ev)
		case ev.objectID == notification && ev.opcode == extIdleNotificationEventIdled:
			onChange(true)
		case ev.objectID == notification && ev.opcode == extIdleNotificationEventResumed:
			onChange(false)
		}
	}
}

// idleState turns idled/resumed notifications into an idle duration.
type idleState struct {
	mu        sync.Mutex
	timeout   time.Duration
	active    bool // a notification is set up and reporting
	idle      bool
	idleSince time.Time
}

func (s *idleState) setActive(active bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.active = active
	s.idle = false
}

// change records an idled (idle=true) or resumed event seen at now. "idled"
// arrives timeout after the last input, so that is when idleness began.
func (s *idleState) change(idle bool, now time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.idle = idle
	if idle {
		s.idleSince = now.Add(-s.timeout)
	}
}

// idleFor reports how long the user has been idle at now; ok is false while
// no notification is reporting.
func (s *idleState) idleFor(now time.Time) (time.Duration, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.active {
		return 0, false
	}
	if !s.idle {
		return 0, true
	}
	return max(now.Sub(s.idleSince), 0), true
}
