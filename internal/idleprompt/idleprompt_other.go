//go:build !windows && !darwin && !linux

package idleprompt

import (
	"context"
	"errors"
)

func show(_ context.Context, _ Options, emit func(Kind, error)) {
	emit(Failed, errors.New("the activity check is not available on this platform"))
}
