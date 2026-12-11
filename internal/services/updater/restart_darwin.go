//go:build darwin

package updater

import (
	"log/slog"
	"os/exec"
	"strings"
	"syscall"
)

const systemUpdateSupported = true

// restartAgents restarts the agent of every user running it from exePath:
// launchctl kickstart -k stops it and starts the LaunchAgent again, which runs
// the new binary. Where that fails (the agent was started some other way) the
// process is stopped, and the user's watchdog starts the new one.
func restartAgents(log *slog.Logger, exePath string) {
	out, err := exec.Command("ps", "-axo", "pid=,uid=,command=").Output()
	if err != nil {
		log.Warn("Could not list processes to restart the agents", "error", err)
		return
	}

	for uid, pids := range agentProcesses(string(out), exePath) {
		target := "gui/" + uid + "/com.winsentinel.agent"
		out, err := exec.Command("launchctl", "kickstart", "-k", target).CombinedOutput()
		if err == nil {
			continue
		}
		log.Warn("launchctl kickstart failed; stopping the agent for its watchdog to restart",
			"target", target, "error", err, "output", strings.TrimSpace(string(out)))
		for _, pid := range pids {
			_ = syscall.Kill(pid, syscall.SIGTERM)
		}
	}
}
