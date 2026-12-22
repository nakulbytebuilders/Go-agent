//go:build linux

package idleprompt

import (
	"context"
	"errors"
	"os/exec"
	"strconv"

	"github.com/monitoring-agent/agent/internal/linuxdesktop"
)

// errNoDialogTool means neither zenity (GNOME and most desktops) nor kdialog
// (KDE) is installed. The packages recommend zenity.
var errNoDialogTool = errors.New("neither zenity nor kdialog is installed: install zenity to show the activity check")

// show runs zenity, or kdialog on KDE (or when zenity is missing). Both work on
// X11 and Wayland.
func show(ctx context.Context, opts Options, emit func(Kind, error)) {
	// The systemd user unit may start before the desktop exports DISPLAY /
	// WAYLAND_DISPLAY; a dialog needs them.
	linuxdesktop.ImportSessionEnv()

	zenity, zenityErr := exec.LookPath("zenity")
	kdialog, kdialogErr := exec.LookPath("kdialog")
	useKDialog := kdialogErr == nil && (zenityErr != nil || linuxdesktop.IsKDE())

	text := headline(opts) + "\n\n" + warning(opts, opts.Respond)

	switch {
	case useKDialog:
		// kdialog has no timeout of its own: the tracker takes it away.
		cmd := exec.CommandContext(ctx, kdialog, "--title", title, "--yesno", text,
			"--yes-label", workingLabel, "--no-label", awayLabel)
		runDialog(ctx, cmd, emit, func(code int, _ string) Kind {
			switch code {
			case 0:
				return Working
			case 1:
				return Away
			}
			return Dismissed
		})
	case zenityErr == nil:
		// An info dialog whose OK is "I'm still working" plus an extra "I'm
		// away" button: closing the window then reads as dismissed rather
		// than as one of the answers.
		cmd := exec.CommandContext(ctx, zenity, "--info", "--no-markup", "--width=420",
			"--title", title, "--text", text,
			"--ok-label", workingLabel, "--extra-button", awayLabel,
			"--timeout", strconv.Itoa(selfClose(opts)))
		runDialog(ctx, cmd, emit, func(code int, out string) Kind {
			switch {
			case code == 0:
				return Working
			case out == awayLabel:
				return Away
			case code == 5: // timed out
				return 0
			}
			return Dismissed
		})
	default:
		emit(Failed, errNoDialogTool)
	}
}
