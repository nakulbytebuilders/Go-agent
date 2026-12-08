//go:build linux

package linuxdesktop

import (
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"time"

	"github.com/godbus/dbus/v5"
)

// Wayland gives no client a way to ask which window has focus; on KDE Plasma
// only KWin knows. The agent loads a small KWin script that calls back over
// D-Bus whenever the active window, or its title, changes.

const (
	kwinBusName    = "com.winsentinel.Agent"
	kwinObjectPath = "/com/winsentinel/Agent"
	kwinInterface  = "com.winsentinel.Agent"
	kwinScriptName = "winsentinel-activewindow"

	// kwinRefresh reloads the script when KWin has been quiet this long. KWin
	// forgets loaded scripts when it restarts, and a fresh load reports the
	// active window at once, so a long stay in one window costs one reload a
	// minute.
	kwinRefresh = 60 * time.Second
	// kwinRetry spaces out attempts to reach the session bus or KWin.
	kwinRetry = 30 * time.Second
)

// kwinScript runs inside KWin. Plasma 6 has workspace.windowList and
// windowActivated; Plasma 5 has clientList and clientActivated. Every value
// is sent as a string: KWin converts JavaScript numbers to D-Bus doubles.
const kwinScript = `
var current = null;

function send() {
    var w = current;
    callDBus("com.winsentinel.Agent", "/com/winsentinel/Agent", "com.winsentinel.Agent", "Update",
        w && w.caption ? String(w.caption) : "",
        w && w.pid ? String(w.pid) : "0",
        w && w.resourceClass ? String(w.resourceClass) : "");
}

function onActivated(w) {
    if (current && current.captionChanged) {
        try { current.captionChanged.disconnect(send); } catch (e) {}
    }
    current = w;
    if (current && current.captionChanged) {
        current.captionChanged.connect(send);
    }
    send();
}

if (workspace.windowList) {
    workspace.windowActivated.connect(onActivated);
    onActivated(workspace.activeWindow);
} else {
    workspace.clientActivated.connect(onActivated);
    onActivated(workspace.activeClient);
}
`

// Window is the focused window as the desktop reports it.
type Window struct {
	Title         string
	PID           int
	ResourceClass string
}

type kwinTracker struct {
	mu         sync.Mutex
	conn       *dbus.Conn
	window     Window
	have       bool
	lastUpdate time.Time
	lastLoad   time.Time
	lastErr    string
}

var kwin kwinTracker

// kwinActiveWindow returns the window KWin last reported. ok is false until
// KWin has reported one, or when it cannot be reached.
func kwinActiveWindow() (Window, bool) {
	return kwin.get()
}

func (k *kwinTracker) get() (Window, bool) {
	k.mu.Lock()
	defer k.mu.Unlock()

	now := time.Now()
	if k.conn == nil {
		if !k.lastLoad.IsZero() && now.Sub(k.lastLoad) < kwinRetry {
			return Window{}, false
		}
		k.lastLoad = now
		if err := k.connect(); err != nil {
			k.logOnce("KWin active-window tracking unavailable", err)
			return Window{}, false
		}
	} else if now.Sub(k.lastUpdate) > kwinRefresh && now.Sub(k.lastLoad) > kwinRefresh {
		k.lastLoad = now
		if err := k.loadScript(); err != nil {
			k.logOnce("Failed to reload the KWin script", err)
		}
	}
	return k.window, k.have
}

func (k *kwinTracker) logOnce(msg string, err error) {
	if err.Error() == k.lastErr {
		return
	}
	k.lastErr = err.Error()
	slog.Default().Warn(msg, "error", err)
}

func (k *kwinTracker) connect() error {
	conn, err := dbus.ConnectSessionBus()
	if err != nil {
		return fmt.Errorf("connect to session bus: %w", err)
	}
	reply, err := conn.RequestName(kwinBusName, dbus.NameFlagDoNotQueue)
	if err != nil {
		conn.Close()
		return fmt.Errorf("request bus name: %w", err)
	}
	if reply != dbus.RequestNameReplyPrimaryOwner {
		conn.Close()
		return fmt.Errorf("bus name %s is already taken (is another agent running?)", kwinBusName)
	}
	if err := conn.Export(&kwinReceiver{k: k}, kwinObjectPath, kwinInterface); err != nil {
		conn.Close()
		return fmt.Errorf("export receiver: %w", err)
	}
	k.conn = conn

	if err := k.loadScript(); err != nil {
		// Keep the connection: the script is retried after kwinRefresh.
		return err
	}
	k.lastErr = ""
	return nil
}

// loadScript (re)loads the script into KWin and starts it.
func (k *kwinTracker) loadScript() error {
	path := filepath.Join(runtimeDir(), "winsentinel-kwin-activewindow.js")
	if err := os.WriteFile(path, []byte(kwinScript), 0o600); err != nil {
		return fmt.Errorf("write KWin script: %w", err)
	}

	scripting := k.conn.Object("org.kde.KWin", "/Scripting")
	// A copy left loaded by an earlier agent run would make loadScript fail.
	_ = scripting.Call("org.kde.kwin.Scripting.unloadScript", 0, kwinScriptName).Err

	var id int32
	if err := scripting.Call("org.kde.kwin.Scripting.loadScript", 0, path, kwinScriptName).Store(&id); err != nil {
		return fmt.Errorf("KWin loadScript: %w", err)
	}
	if id < 0 {
		return errors.New("KWin refused to load the script")
	}

	// The loaded script's object is /Scripting/Script<id> on Plasma 6 and
	// /<id> on Plasma 5.
	var runErr error
	for _, p := range []string{fmt.Sprintf("/Scripting/Script%d", id), fmt.Sprintf("/%d", id)} {
		runErr = k.conn.Object("org.kde.KWin", dbus.ObjectPath(p)).Call("org.kde.kwin.Script.run", 0).Err
		if runErr == nil {
			return nil
		}
	}
	return fmt.Errorf("KWin run script: %w", runErr)
}

// kwinReceiver is the D-Bus object the KWin script calls.
type kwinReceiver struct {
	k *kwinTracker
}

// Update is called by the KWin script with the active window's title, pid
// and resource class (all strings).
func (r *kwinReceiver) Update(title, pid, resourceClass string) *dbus.Error {
	n, _ := strconv.Atoi(pid)
	r.k.mu.Lock()
	defer r.k.mu.Unlock()
	r.k.window = Window{Title: title, PID: n, ResourceClass: resourceClass}
	r.k.have = true
	r.k.lastUpdate = time.Now()
	return nil
}

// runtimeDir is the per-user runtime directory, which only this user (and
// KWin, running as the same user) can read.
func runtimeDir() string {
	if dir := os.Getenv("XDG_RUNTIME_DIR"); dir != "" {
		return dir
	}
	if dir := fmt.Sprintf("/run/user/%d", os.Getuid()); isDir(dir) {
		return dir
	}
	return os.TempDir()
}

func isDir(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.IsDir()
}
