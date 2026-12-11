//go:build !linux && !darwin

package updater

import "log/slog"

// Windows agents replace and relaunch themselves (see apply).
const systemUpdateSupported = false

func restartAgents(*slog.Logger, string) {}
