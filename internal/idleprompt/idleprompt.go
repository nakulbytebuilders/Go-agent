// Package idleprompt puts the "Are you still working?" question on the
// user's screen and reports what they did with it. It only shows and reports:
// deciding what an answer (or no answer) means for the user's time is the
// input tracker's job.
package idleprompt

import (
	"context"
	"fmt"
	"time"
)

// Kind says what happened to a prompt.
type Kind int

const (
	// Shown: the question is on screen; the time to answer runs from now.
	Shown Kind = iota + 1
	// Working: the user clicked "I'm still working".
	Working
	// Away: the user clicked "I'm away".
	Away
	// Dismissed: the user closed the prompt without choosing. They are at the
	// machine, so it counts as working.
	Dismissed
	// Failed: the prompt could not be shown (Err says why).
	Failed
)

func (k Kind) String() string {
	switch k {
	case Shown:
		return "shown"
	case Working:
		return "working"
	case Away:
		return "away"
	case Dismissed:
		return "dismissed"
	case Failed:
		return "failed"
	}
	return fmt.Sprintf("kind(%d)", int(k))
}

// Event is something that happened to a prompt, at At.
type Event struct {
	Kind Kind
	At   time.Time
	Err  error
}

// Options describe the question.
type Options struct {
	Since   time.Time     // the user's last input
	Respond time.Duration // time to answer before counting as away
}

const (
	title        = "Activity check"
	workingLabel = "I'm still working"
	awayLabel    = "I'm away"

	// selfCloseMargin keeps a prompt on screen a little past the time to
	// answer, so the tracker (which takes it away) always decides first.
	selfCloseMargin = 15 * time.Second

	// shownAfter is how long a dialog program must keep running before it
	// counts as on screen. One that cannot reach the display fails sooner.
	shownAfter = 1500 * time.Millisecond
)

// Show puts the question on screen and returns at once. What happens to it
// arrives on the returned channel: Shown, then one of Working, Away or
// Dismissed; or Failed. The channel is closed after the last event.
// Cancelling ctx takes the prompt away (and sends nothing more).
func Show(ctx context.Context, opts Options) <-chan Event {
	ch := make(chan Event, 4)
	go func() {
		defer close(ch)
		show(ctx, opts, func(kind Kind, err error) {
			if ctx.Err() != nil && kind != Shown {
				return
			}
			ch <- Event{Kind: kind, At: time.Now().Round(0), Err: err}
		})
	}()
	return ch
}

// headline is the question's first lines.
func headline(opts Options) string {
	return fmt.Sprintf("No keyboard or mouse activity since %s.\nAre you still working?", opts.Since.Local().Format("15:04"))
}

// warning says what not answering does, with the time left.
func warning(opts Options, left time.Duration) string {
	return fmt.Sprintf("If you do not answer within %s, you will be counted as away from %s.",
		formatLeft(left), opts.Since.Local().Format("15:04"))
}

func formatLeft(d time.Duration) string {
	if d < 0 {
		d = 0
	}
	secs := int(d.Round(time.Second) / time.Second)
	if secs >= 60 && secs%60 == 0 {
		if secs == 60 {
			return "1 minute"
		}
		return fmt.Sprintf("%d minutes", secs/60)
	}
	return fmt.Sprintf("%d:%02d", secs/60, secs%60)
}
