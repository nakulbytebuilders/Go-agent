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
	return desktopListHas(currentDesktop, "KDE")
}

// isGNOMEDesktop reports whether XDG_CURRENT_DESKTOP names GNOME, e.g.
// "GNOME" or Ubuntu's "ubuntu:GNOME".
func isGNOMEDesktop(currentDesktop string) bool {
	return desktopListHas(currentDesktop, "GNOME")
}

func desktopListHas(currentDesktop, name string) bool {
	for _, d := range strings.Split(currentDesktop, ":") {
		if strings.EqualFold(strings.TrimSpace(d), name) {
			return true
		}
	}
	return false
}

// parseGVariantStringList reads a string list as `gsettings get` prints it:
// "['a@b', 'c@d']", or "@as []" when empty.
func parseGVariantStringList(s string) []string {
	s = strings.TrimSpace(s)
	s = strings.TrimPrefix(s, "@as")
	s = strings.TrimSpace(s)
	s = strings.TrimPrefix(s, "[")
	s = strings.TrimSuffix(s, "]")
	var list []string
	for _, item := range strings.Split(s, ",") {
		item = strings.TrimSpace(item)
		item = strings.Trim(item, `'"`)
		if item != "" {
			list = append(list, item)
		}
	}
	return list
}

// formatGVariantStringList writes a list `gsettings set` accepts. Extension
// UUIDs hold no quotes, so none are escaped.
func formatGVariantStringList(list []string) string {
	if len(list) == 0 {
		return "@as []"
	}
	quoted := make([]string, len(list))
	for i, item := range list {
		quoted[i] = "'" + item + "'"
	}
	return "[" + strings.Join(quoted, ", ") + "]"
}

func appendMissing(list []string, item string) []string {
	for _, v := range list {
		if v == item {
			return list
		}
	}
	return append(list, item)
}

func without(list []string, item string) []string {
	out := list[:0]
	for _, v := range list {
		if v != item {
			out = append(out, v)
		}
	}
	return out
}
