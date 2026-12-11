package updater

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/monitoring-agent/agent/internal/config"
)

// The Linux packages and the macOS .pkg install the agent into a root-owned
// folder (/opt/winsentinel, /Library/Application Support/WinSentinel) and run
// it as each user, who therefore cannot replace it. `agent -system-update` is
// the root side of auto-update there: a systemd timer (Linux) or a
// LaunchDaemon (macOS) runs it every hour. It takes the same offer, and makes
// the same checks, as the Windows agent's own updater, swaps the binary, and
// restarts the agents running the old one.

// installerConfigPaths are where the packages leave the settings the server
// baked into them: next to the binary on macOS, in /etc on Linux.
func installerConfigPaths(exePath string) []string {
	return []string{
		filepath.Join(filepath.Dir(exePath), "installer_config.json"),
		"/etc/winsentinel/installer_config.json",
	}
}

// installedServerURL is the server_url of the first installer config found.
func installedServerURL(paths []string) (string, error) {
	for _, path := range paths {
		data, err := os.ReadFile(path)
		if err != nil {
			continue
		}
		var cfg struct {
			ServerURL string `json:"server_url"`
		}
		if err := json.Unmarshal(data, &cfg); err != nil {
			return "", fmt.Errorf("%s: %w", path, err)
		}
		u, err := url.Parse(cfg.ServerURL)
		if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" {
			return "", fmt.Errorf("%s: server_url %q is not an http(s) URL", path, cfg.ServerURL)
		}
		return cfg.ServerURL, nil
	}
	return "", fmt.Errorf("no installer config found (looked in %v)", paths)
}

// SystemUpdate checks the server named in the installed config for a newer
// agent and, if there is one, installs it over the running binary and
// restarts the agents.
func SystemUpdate(ctx context.Context, log *slog.Logger) error {
	if !systemUpdateSupported {
		return errors.New("-system-update is for the Linux and macOS packages; Windows agents update themselves")
	}

	exePath, err := os.Executable()
	if err != nil {
		return err
	}
	if resolved, err := filepath.EvalSymlinks(exePath); err == nil {
		exePath = resolved
	}

	serverURL, err := installedServerURL(installerConfigPaths(exePath))
	if err != nil {
		return err
	}

	u := NewUpdaterService(serverURL, "", config.ServerConfig{APIURL: serverURL}.SkipTLSVerify())
	u.log = log
	u.exePath = exePath
	return u.systemUpdate(ctx, func() { restartAgents(log, exePath) })
}

// systemUpdate installs a verified newer binary at u.exePath and calls
// restart. Unix lets a running binary be replaced: processes still running the
// old one keep it until they are restarted.
func (u *UpdaterService) systemUpdate(ctx context.Context, restart func()) error {
	offer, err := u.fetchOffer(ctx)
	if err != nil {
		return err
	}
	if !offer.UpdateAvailable || offer.DownloadURL == "" {
		u.log.Info("Agent is up to date", "current_version", u.version)
		return nil
	}

	// Beside the binary, so the rename below is atomic and stays on one disk;
	// a rename also keeps a running process's code signature valid on macOS,
	// where writing over the file in place can get the process killed.
	newPath := filepath.Join(filepath.Dir(u.exePath), "."+filepath.Base(u.exePath)+".new")
	ok, err := u.fetchVerified(ctx, offer, newPath)
	if !ok {
		return err
	}

	if err := os.Chmod(newPath, 0o755); err != nil {
		_ = os.Remove(newPath)
		return fmt.Errorf("failed to make the new agent executable: %w", err)
	}
	if err := os.Rename(newPath, u.exePath); err != nil {
		_ = os.Remove(newPath)
		return fmt.Errorf("failed to install the new agent: %w", err)
	}

	u.log.Info("Agent updated; restarting the running agents", "from", u.version, "to", offer.LatestVersion, "exe", u.exePath)
	restart()
	return nil
}

// agentProcesses picks, from `ps -axo pid=,uid=,command=` output, the agents
// started from exePath (the LaunchAgent runs "<exePath> -config ..."), by uid.
// Used on macOS, where there is no /proc.
func agentProcesses(ps, exePath string) map[string][]int {
	byUID := map[string][]int{}
	prefix := exePath + " -config"
	for _, line := range strings.Split(ps, "\n") {
		fields := strings.Fields(line)
		if len(fields) < 3 {
			continue
		}
		pid, err := strconv.Atoi(fields[0])
		if err != nil {
			continue
		}
		if strings.HasPrefix(strings.Join(fields[2:], " "), prefix) {
			byUID[fields[1]] = append(byUID[fields[1]], pid)
		}
	}
	return byUID
}
