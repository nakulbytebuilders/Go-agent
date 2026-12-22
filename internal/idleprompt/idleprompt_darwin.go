//go:build darwin

package idleprompt

import (
	"context"
	"fmt"
	"os/exec"
	"strings"
)

// show uses AppleScript's own dialog: nothing to install and no permission to
// grant, since osascript shows it itself (asking System Events would need the
// Automation permission). The agent runs as a LaunchAgent in the user's
// session, so it reaches their screen.
func show(ctx context.Context, opts Options, emit func(Kind, error)) {
	script := fmt.Sprintf(`activate
display dialog %s & linefeed & linefeed & %s with title %s buttons {%s, %s} giving up after %d with icon caution`,
		appleString(strings.ReplaceAll(headline(opts), "\n", " ")),
		appleString(warning(opts, opts.Respond)),
		appleString(title), appleString(awayLabel), appleString(workingLabel), selfClose(opts))

	cmd := exec.CommandContext(ctx, "/usr/bin/osascript", "-e", script)
	runDialog(ctx, cmd, emit, func(code int, out string) Kind {
		switch {
		case strings.Contains(out, "gave up:true"):
			return 0
		case strings.Contains(out, "button returned:"+awayLabel):
			return Away
		case strings.Contains(out, "button returned:"+workingLabel):
			return Working
		}
		return Dismissed
	})
}

// appleString quotes s as an AppleScript string literal.
func appleString(s string) string {
	s = strings.ReplaceAll(s, `\`, `\\`)
	s = strings.ReplaceAll(s, `"`, `\"`)
	return `"` + s + `"`
}
