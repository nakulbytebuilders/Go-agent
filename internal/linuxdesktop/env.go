package linuxdesktop

import "strings"

// sessionVars are the variables a desktop session sets that the agent needs to
// reach the display, the compositor and the session bus.
var sessionVars = []string{
	"DISPLAY",
	"WAYLAND_DISPLAY",
	"XAUTHORITY",
	"XDG_SESSION_TYPE",
	"XDG_CURRENT_DESKTOP",
	"KDE_SESSION_VERSION",
	"DBUS_SESSION_BUS_ADDRESS",
}

// parseShowEnvironment reads the output of `systemctl --user show-environment`:
// one KEY=VALUE per line. Values with special characters come quoted as
// $'...' or '...'; the quotes are removed (escapes inside are left as they are,
// none of the session variables use them).
func parseShowEnvironment(out string) map[string]string {
	env := make(map[string]string)
	for _, line := range strings.Split(out, "\n") {
		line = strings.TrimRight(line, "\r")
		key, value, found := strings.Cut(line, "=")
		if !found || key == "" {
			continue
		}
		switch {
		case strings.HasPrefix(value, "$'") && strings.HasSuffix(value, "'") && len(value) >= 3:
			value = value[2 : len(value)-1]
		case strings.HasPrefix(value, "'") && strings.HasSuffix(value, "'") && len(value) >= 2:
			value = value[1 : len(value)-1]
		}
		env[key] = value
	}
	return env
}

// isKDEDesktop reports whether XDG_CURRENT_DESKTOP names KDE (it is a
// colon-separated list, e.g. "KDE" or "KDE:plasma").
func isKDEDesktop(currentDesktop string) bool {
	for _, d := range strings.Split(currentDesktop, ":") {
		if strings.EqualFold(strings.TrimSpace(d), "KDE") {
			return true
		}
	}
	return false
}
