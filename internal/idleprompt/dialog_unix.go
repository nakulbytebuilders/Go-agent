//go:build darwin || linux

package idleprompt

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os/exec"
	"strings"
	"time"
)

// runDialog runs a dialog program and reports through emit. It counts as on
// screen once it has run for shownAfter; one that ends sooner without an
// answer failed. decide turns its exit code and output into an answer, or 0
// when it gave up by itself (the tracker decides about that).
func runDialog(ctx context.Context, cmd *exec.Cmd, emit func(Kind, error), decide func(code int, out string) Kind) {
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Start(); err != nil {
		emit(Failed, fmt.Errorf("start %s: %w", cmd.Path, err))
		return
	}

	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()

	shown := false
	timer := time.NewTimer(shownAfter)
	defer timer.Stop()

	for {
		select {
		case <-timer.C:
			shown = true
			emit(Shown, nil)
		case err := <-done:
			if ctx.Err() != nil {
				return // taken away
			}
			code := 0
			var exitErr *exec.ExitError
			if errors.As(err, &exitErr) {
				code = exitErr.ExitCode()
			} else if err != nil {
				emit(Failed, err)
				return
			}
			kind := decide(code, strings.TrimSpace(stdout.String()))
			if !shown {
				if kind == 0 || (kind == Dismissed && code != 0) {
					emit(Failed, fmt.Errorf("%s ended at once (exit %d): %s", cmd.Path, code, strings.TrimSpace(stderr.String())))
					return
				}
				emit(Shown, nil)
			}
			if kind != 0 {
				emit(kind, nil)
			}
			return
		}
	}
}

// selfClose is how many whole seconds a dialog may stay up on its own.
func selfClose(opts Options) int {
	return int((opts.Respond + selfCloseMargin).Round(time.Second) / time.Second)
}
