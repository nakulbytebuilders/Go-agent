//go:build linux

package linuxdesktop

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"image"
	_ "image/jpeg"
	_ "image/png"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/godbus/dbus/v5"
)

// On Wayland desktops other than KDE Plasma (GNOME above all) no client may
// read the screen directly: the X11 capture only sees XWayland windows and
// returns a black frame. The one sanctioned route is the xdg-desktop-portal
// Screenshot interface, asked non-interactively. Unsandboxed apps get the
// shot without a dialog; where the portal does ask, the answer is stored and
// it does not ask again.

const (
	portalBusName    = "org.freedesktop.portal.Desktop"
	portalObjectPath = "/org/freedesktop/portal/desktop"
	portalScreenshot = "org.freedesktop.portal.Screenshot"
	portalRequest    = "org.freedesktop.portal.Request"

	// portalTimeout covers the first call, when the portal may wait for the
	// user to answer a permission dialog.
	portalTimeout = 60 * time.Second
)

func capturePortal() (image.Image, error) {
	conn, err := dbus.ConnectSessionBus()
	if err != nil {
		return nil, fmt.Errorf("connect to the session bus: %w", err)
	}
	defer conn.Close()

	token, err := portalToken()
	if err != nil {
		return nil, err
	}

	// Subscribe to the Response signal on the request path before calling,
	// or a fast portal can answer before the agent is listening.
	sender := strings.ReplaceAll(strings.TrimPrefix(conn.Names()[0], ":"), ".", "_")
	requestPath := dbus.ObjectPath("/org/freedesktop/portal/desktop/request/" + sender + "/" + token)
	if err := conn.AddMatchSignal(
		dbus.WithMatchObjectPath(requestPath),
		dbus.WithMatchInterface(portalRequest),
		dbus.WithMatchMember("Response"),
	); err != nil {
		return nil, fmt.Errorf("subscribe to the portal response: %w", err)
	}
	signals := make(chan *dbus.Signal, 4)
	conn.Signal(signals)

	options := map[string]dbus.Variant{
		"handle_token": dbus.MakeVariant(token),
		"interactive":  dbus.MakeVariant(false),
	}
	var handle dbus.ObjectPath
	call := conn.Object(portalBusName, portalObjectPath).Call(portalScreenshot+".Screenshot", 0, "", options)
	if call.Err != nil {
		return nil, fmt.Errorf("xdg-desktop-portal Screenshot call failed (is xdg-desktop-portal installed?): %w", call.Err)
	}
	if err := call.Store(&handle); err != nil {
		return nil, fmt.Errorf("read the portal request handle: %w", err)
	}

	timeout := time.NewTimer(portalTimeout)
	defer timeout.Stop()
	for {
		select {
		case sig := <-signals:
			if sig == nil || sig.Name != portalRequest+".Response" {
				continue
			}
			if sig.Path != requestPath && sig.Path != handle {
				continue
			}
			return readPortalResponse(sig)
		case <-timeout.C:
			return nil, errors.New("xdg-desktop-portal gave no screenshot in time (a permission dialog may be waiting)")
		}
	}
}

func readPortalResponse(sig *dbus.Signal) (image.Image, error) {
	if len(sig.Body) < 2 {
		return nil, errors.New("malformed portal response")
	}
	code, _ := sig.Body[0].(uint32)
	switch code {
	case 0:
	case 1:
		return nil, errors.New("screenshot permission was refused on this desktop")
	default:
		return nil, fmt.Errorf("xdg-desktop-portal could not take the screenshot (response %d)", code)
	}

	results, _ := sig.Body[1].(map[string]dbus.Variant)
	uriVar, ok := results["uri"]
	if !ok {
		return nil, errors.New("portal response has no screenshot uri")
	}
	uri, _ := uriVar.Value().(string)
	parsed, err := url.Parse(uri)
	if err != nil || parsed.Scheme != "file" || parsed.Path == "" {
		return nil, fmt.Errorf("unexpected portal screenshot uri %q", uri)
	}

	// The portal writes the shot into the user's Pictures folder; the agent
	// keeps its own copy, so remove the file rather than fill that folder.
	path := parsed.Path
	defer os.Remove(path)

	f, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("open portal screenshot: %w", err)
	}
	defer f.Close()
	img, _, err := image.Decode(f)
	if err != nil {
		return nil, fmt.Errorf("decode portal screenshot: %w", err)
	}
	return img, nil
}

func portalToken() (string, error) {
	b := make([]byte, 8)
	if _, err := rand.Read(b); err != nil {
		return "", fmt.Errorf("make portal token: %w", err)
	}
	return "winsentinel_" + hex.EncodeToString(b), nil
}
