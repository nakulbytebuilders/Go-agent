//go:build linux

package updater

import (
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
)

const systemUpdateSupported = true

// restartAgents makes everything that runs the agent binary run the new one:
// the key and click counter (a system service), and the agent and watchdog of
// every logged-in user (systemd user services), the way the packages'
// install scripts restart them. try-restart leaves units that are not
// running alone.
func restartAgents(log *slog.Logger, exePath string) {
	run := func(name string, args ...string) {
		if out, err := exec.Command(name, args...).CombinedOutput(); err != nil {
			log.Warn("Restart command failed", "command", name+" "+strings.Join(args, " "),
				"error", err, "output", strings.TrimSpace(string(out)))
		}
	}

	run("systemctl", "try-restart", "winsentinel-input.service")

	for _, uid := range loggedInUIDs("/run/user") {
		user := userName(uid)
		if user == "" {
			continue
		}
		run("runuser", "-u", user, "--", "env",
			"XDG_RUNTIME_DIR=/run/user/"+uid,
			"DBUS_SESSION_BUS_ADDRESS=unix:path=/run/user/"+uid+"/bus",
			"systemctl", "--user", "try-restart", "winsentinel-agent.service", "winsentinel-watchdog.service")
	}

	// An agent the watchdog started by itself is no systemd unit and still
	// runs the old binary: stop it, and the watchdog starts the new one.
	time.Sleep(3 * time.Second)
	stopProcessesRunning(log, "/proc", exePath)
}

// loggedInUIDs are the users (uid 1000 and up) with a running systemd user
// manager, found by their session bus socket in runDir.
func loggedInUIDs(runDir string) []string {
	entries, err := os.ReadDir(runDir)
	if err != nil {
		return nil
	}
	var uids []string
	for _, e := range entries {
		n, err := strconv.Atoi(e.Name())
		if err != nil || n < 1000 {
			continue
		}
		if fi, err := os.Stat(filepath.Join(runDir, e.Name(), "bus")); err != nil || fi.Mode()&os.ModeSocket == 0 {
			continue
		}
		uids = append(uids, e.Name())
	}
	return uids
}

// userName asks getent, so that users from LDAP or SSSD are found too.
func userName(uid string) string {
	out, err := exec.Command("getent", "passwd", uid).Output()
	if err != nil {
		return ""
	}
	name, _, _ := strings.Cut(strings.TrimSpace(string(out)), ":")
	return name
}

// stopProcessesRunning sends SIGTERM to every process, other than this one,
// whose executable is the file at exePath that was just replaced: the kernel
// shows it as "<path> (deleted)".
func stopProcessesRunning(log *slog.Logger, procDir, exePath string) {
	entries, err := os.ReadDir(procDir)
	if err != nil {
		return
	}
	self := os.Getpid()
	replaced := exePath + " (deleted)"
	for _, e := range entries {
		pid, err := strconv.Atoi(e.Name())
		if err != nil || pid == self {
			continue
		}
		if exe, err := os.Readlink(filepath.Join(procDir, e.Name(), "exe")); err != nil || exe != replaced {
			continue
		}
		log.Info("Stopping a process still running the old agent", "pid", pid)
		_ = syscall.Kill(pid, syscall.SIGTERM)
	}
}
