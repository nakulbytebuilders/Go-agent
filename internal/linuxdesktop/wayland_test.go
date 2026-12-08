package linuxdesktop

import (
	"bytes"
	"errors"
	"net"
	"testing"
	"time"
)

func TestStringsAreNulTerminatedAndPaddedToFourBytes(t *testing.T) {
	got := wlArgs{}.str("wl_seat")
	// length 8 (7 chars + NUL), then "wl_seat\0": already a multiple of 4.
	want := append(wlEndian.AppendUint32(nil, 8), "wl_seat\x00"...)
	if !bytes.Equal(got, want) {
		t.Fatalf("str(wl_seat) = %v, want %v", got, want)
	}

	got = wlArgs{}.str("ext_idle_notifier_v1") // 20 chars + NUL = 21, padded to 24
	if len(got) != 4+24 {
		t.Fatalf("encoded length = %d, want 28", len(got))
	}
	r := argReader{b: got}
	if s := r.str(); s != "ext_idle_notifier_v1" || r.err != nil || len(r.b) != 0 {
		t.Fatalf("round trip = %q, err %v, %d bytes left", s, r.err, len(r.b))
	}
}

func TestMessageHeaderCarriesSizeAndOpcode(t *testing.T) {
	msg := encodeMessage(7, 2, wlArgs{}.uint(42))
	ev, err := readEvent(bytes.NewReader(msg))
	if err != nil {
		t.Fatal(err)
	}
	if ev.objectID != 7 || ev.opcode != 2 || len(ev.args) != 4 || wlEndian.Uint32(ev.args) != 42 {
		t.Fatalf("decoded %+v", ev)
	}
}

func TestTruncatedEventIsAnError(t *testing.T) {
	r := argReader{b: wlArgs{}.uint(50)} // says 50 bytes of string, has none
	_ = r.str()
	if r.err == nil {
		t.Fatal("expected an error for a truncated string")
	}
}

// fakeCompositor answers the client like a compositor would: it announces the
// globals, completes the sync, and records the requests it receives.
type fakeCompositor struct {
	t        *testing.T
	conn     net.Conn
	requests []wlEvent
}

func (f *fakeCompositor) read() wlEvent {
	f.t.Helper()
	ev, err := readEvent(f.conn)
	if err != nil {
		f.t.Errorf("compositor read: %v", err)
	}
	f.requests = append(f.requests, ev)
	return ev
}

func (f *fakeCompositor) send(objectID uint32, opcode uint16, args wlArgs) {
	if _, err := f.conn.Write(encodeMessage(objectID, opcode, args)); err != nil {
		f.t.Errorf("compositor write: %v", err)
	}
}

// handshake reads get_registry and sync, announces globals and completes the
// sync. It returns the registry id.
func (f *fakeCompositor) handshake(globals map[string]uint32) uint32 {
	getRegistry := f.read()
	registry := wlEndian.Uint32(getRegistry.args)
	sync := f.read()
	callback := wlEndian.Uint32(sync.args)

	name := uint32(1)
	for _, iface := range []string{"wl_compositor", seatInterface, idleNotifierInterface} {
		if version, ok := globals[iface]; ok {
			f.send(registry, wlRegistryEventGlobal, wlArgs{}.uint(name).str(iface).uint(version))
		}
		name++
	}
	f.send(callback, wlCallbackEventDone, wlArgs{}.uint(0))
	return registry
}

func TestIdleNotificationsDriveTheIdleState(t *testing.T) {
	client, server := net.Pipe()
	defer client.Close()
	f := &fakeCompositor{t: t, conn: server}

	state := &idleState{timeout: time.Second}
	ready := make(chan struct{})
	changes := make(chan bool, 4)
	done := make(chan error, 1)
	go func() {
		done <- watchIdle(client, time.Second,
			func() { state.setActive(true); close(ready) },
			func(idle bool) { state.change(idle, time.Now()); changes <- idle })
	}()

	registry := f.handshake(map[string]uint32{seatInterface: 9, idleNotifierInterface: 2})

	bindSeat := f.read()
	r := argReader{b: bindSeat.args}
	if r.uint() != 2 || r.str() != seatInterface || r.uint() != 1 || bindSeat.objectID != registry {
		t.Fatalf("unexpected seat bind %+v", bindSeat)
	}
	seatID := r.uint()

	bindNotifier := f.read()
	r = argReader{b: bindNotifier.args}
	if r.uint() != 3 || r.str() != idleNotifierInterface || r.uint() != 2 {
		t.Fatalf("unexpected notifier bind %+v", bindNotifier)
	}
	notifierID := r.uint()

	get := f.read()
	if get.objectID != notifierID || get.opcode != extIdleNotifierGetInputIdleNotification {
		t.Fatalf("version 2 must ask for an input idle notification, got %+v", get)
	}
	r = argReader{b: get.args}
	notification := r.uint()
	if timeout := r.uint(); timeout != 1000 {
		t.Fatalf("timeout = %dms, want 1000", timeout)
	}
	if seat := r.uint(); seat != seatID {
		t.Fatalf("notification is for seat %d, want %d", seat, seatID)
	}

	<-ready
	if d, ok := state.idleFor(time.Now()); !ok || d != 0 {
		t.Fatalf("before any event: idle %v ok %v, want 0 true", d, ok)
	}

	f.send(notification, extIdleNotificationEventIdled, nil)
	if !<-changes {
		t.Fatal("expected idled")
	}
	if d, _ := state.idleFor(time.Now()); d < time.Second {
		t.Fatalf("idle time %v must include the notification timeout", d)
	}

	f.send(notification, extIdleNotificationEventResumed, nil)
	if <-changes {
		t.Fatal("expected resumed")
	}
	if d, ok := state.idleFor(time.Now()); !ok || d != 0 {
		t.Fatalf("after resumed: idle %v ok %v, want 0 true", d, ok)
	}

	server.Close()
	if err := <-done; err == nil {
		t.Fatal("watchIdle must return when the connection closes")
	}
}

func TestVersionOneUsesThePlainIdleNotification(t *testing.T) {
	client, server := net.Pipe()
	defer client.Close()
	defer server.Close()
	f := &fakeCompositor{t: t, conn: server}

	go func() { _ = watchIdle(client, time.Second, nil, func(bool) {}) }()

	f.handshake(map[string]uint32{seatInterface: 7, idleNotifierInterface: 1})
	f.read() // bind seat
	bind := f.read()
	r := argReader{b: bind.args}
	r.uint()
	r.str()
	if v := r.uint(); v != 1 {
		t.Fatalf("bound notifier version %d, want 1", v)
	}
	if get := f.read(); get.opcode != extIdleNotifierGetIdleNotification {
		t.Fatalf("opcode %d, want get_idle_notification", get.opcode)
	}
}

func TestCompositorWithoutIdleNotifyIsReported(t *testing.T) {
	client, server := net.Pipe()
	defer client.Close()
	defer server.Close()
	f := &fakeCompositor{t: t, conn: server}

	done := make(chan error, 1)
	go func() { done <- watchIdle(client, time.Second, nil, func(bool) {}) }()
	f.handshake(map[string]uint32{seatInterface: 7})

	if err := <-done; !errors.Is(err, errNoIdleNotifier) {
		t.Fatalf("err = %v, want errNoIdleNotifier", err)
	}
}

func TestIdleStateIsUnknownWhileNotReporting(t *testing.T) {
	s := &idleState{timeout: time.Second}
	if _, ok := s.idleFor(time.Now()); ok {
		t.Fatal("no notification is set up yet")
	}
	s.setActive(true)
	s.change(true, time.Now())
	s.setActive(false)
	if _, ok := s.idleFor(time.Now()); ok {
		t.Fatal("a dropped connection must not keep reporting the old idle time")
	}
}

func TestParseShowEnvironment(t *testing.T) {
	env := parseShowEnvironment("DISPLAY=:0\nWAYLAND_DISPLAY=wayland-0\nXDG_CURRENT_DESKTOP=KDE\n" +
		"QUOTED=$'a b'\nSINGLE='x y'\nnoequals\n=empty\r\n")
	want := map[string]string{
		"DISPLAY": ":0", "WAYLAND_DISPLAY": "wayland-0", "XDG_CURRENT_DESKTOP": "KDE",
		"QUOTED": "a b", "SINGLE": "x y",
	}
	if len(env) != len(want) {
		t.Fatalf("parsed %v, want %v", env, want)
	}
	for k, v := range want {
		if env[k] != v {
			t.Fatalf("%s = %q, want %q", k, env[k], v)
		}
	}
}

func TestIsKDEDesktop(t *testing.T) {
	for desktop, want := range map[string]bool{
		"KDE": true, "kde": true, "KDE:plasma": true, "GNOME": false, "ubuntu:GNOME": false, "": false,
	} {
		if got := isKDEDesktop(desktop); got != want {
			t.Errorf("isKDEDesktop(%q) = %v, want %v", desktop, got, want)
		}
	}
}
