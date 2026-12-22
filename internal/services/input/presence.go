package input

import (
	"time"

	"github.com/monitoring-agent/agent/internal/models"
)

const (
	// IdleThreshold is how long the user can go without a click or keystroke
	// before that stretch counts as idle (neutral hours on the dashboard).
	IdleThreshold = 2 * time.Minute

	// Period names understood by the cloud backend.
	PeriodIdle   = "idle"
	PeriodLocked = "locked"
	PeriodAway   = "away"

	// Why an away period began.
	AwayReasonBreak      = "break"       // the user clicked "I'm away"
	AwayReasonNoResponse = "no_response" // "Are you still working?" went unanswered

	// presenceTick is how often idle/locked state is evaluated.
	presenceTick = time.Second

	// progressInterval is how often a still-open period is re-reported with an
	// extended end time, so a crash or hard shutdown loses at most this much.
	progressInterval = time.Minute

	// suspendGap is the largest gap between two observations that is treated as
	// normal. Anything longer means the machine slept or the process froze.
	suspendGap = 30 * time.Second

	// inputJitter absorbs the small error in last-input times derived from an
	// OS idle counter, so it is not mistaken for the user coming back.
	inputJitter = 5 * time.Second

	// awayGrace is how long after clicking "I'm away" input still belongs to
	// leaving (letting go of the mouse, standing up) rather than coming back.
	awayGrace = 30 * time.Second

	// promptShowTimeout is how long the popup may take to appear. One that
	// never says it is on screen counts as not shown: then nobody is marked
	// away for not answering it.
	promptShowTimeout = 30 * time.Second

	// maxResumeAge is the oldest locked/away period resumed after a restart.
	maxResumeAge = 16 * time.Hour
)

// promptSettings says whether and when to ask "Are you still working?".
// Enabled already folds in working hours, breaks and the company setting.
type promptSettings struct {
	Enabled bool
	After   time.Duration // without input before asking
	Respond time.Duration // to answer before counting as away
}

// openPresence is a locked or away period still open, kept across restarts.
type openPresence struct {
	Name   string    `json:"name"`
	Start  time.Time `json:"start"`
	Reason string    `json:"reason,omitempty"`
}

// presenceTracker turns observations (time of the last click/keystroke, screen
// locked or not, answers to the "Are you still working?" popup) into idle,
// locked and away periods, and says when that popup should be on screen. It
// does no I/O and takes the clock as an argument, so it can be tested without
// sleeping.
//
// Idle periods start at the last click/keystroke, not when the threshold is
// crossed, so the whole no-input stretch counts once it exceeds the threshold.
// Idle is never tracked while the screen is locked or the user is away.
//
// After prompt.After without input the popup is asked for. Any input closes it
// (the user is back: the stretch stays idle). "I'm away" starts an away period
// at the click. No answer within prompt.Respond of the popup appearing starts
// one at the last input. An away period ends at the first input after it
// (or an unlock); a screen locked meanwhile, often by the OS itself, belongs
// to it. Locked and away periods are reported with Open set until the user
// comes back, and stay open if they end without them (the agent stops).
//
// A period is reported while it is still open (see progressInterval) and once
// more when it closes. The backend upserts on (name, start_time), so repeated
// reports only ever extend the period.
type presenceTracker struct {
	threshold time.Duration
	prompt    promptSettings

	lastTick  time.Time
	lastInput time.Time

	idle      bool
	idleStart time.Time
	idleSent  time.Time

	locked    bool
	lockStart time.Time
	lockSent  time.Time

	asking   bool      // the popup should be on screen
	askedFor time.Time // last input the popup is (or was last) about: one popup per idle stretch
	askedAt  time.Time
	shownAt  time.Time // zero until the popup is on screen

	away        bool
	awayStart   time.Time
	awayReason  string
	awaySent    time.Time
	awayFloor   time.Time // input up to this time is not the user coming back
	awayLocked  bool      // the screen was locked during the away period
	returnedAt  time.Time // when the user last came back from an away period
	returnedFor time.Duration
}

func newPresenceTracker(threshold time.Duration, now time.Time) *presenceTracker {
	return &presenceTracker{threshold: threshold, lastTick: now, lastInput: now}
}

// setPrompt changes whether and when to ask. Turning it off (working hours
// ended, a break began) takes back a popup on screen without counting
// anyone away.
func (p *presenceTracker) setPrompt(s promptSettings) {
	p.prompt = s
	if !s.Enabled {
		p.asking = false
	}
}

// noteInput records the time of a click or keystroke. It never moves backwards.
func (p *presenceTracker) noteInput(t time.Time) {
	if t.After(p.lastInput) {
		p.lastInput = t
	}
}

// wantsPrompt reports whether the popup should be on screen, and the last
// input it is about.
func (p *presenceTracker) wantsPrompt() (bool, time.Time) {
	return p.asking, p.askedFor
}

// promptShown records that the popup is on screen; the time to answer runs
// from now.
func (p *presenceTracker) promptShown(now time.Time) {
	if p.asking && p.shownAt.IsZero() {
		p.shownAt = now
	}
}

// promptFailed records that the popup could not be shown. Nobody is counted
// away for not answering it; the stretch stays plain idle.
func (p *presenceTracker) promptFailed() {
	p.asking = false
}

// answerWorking records "I'm still working" (or the popup being closed): the
// user is at the machine.
func (p *presenceTracker) answerWorking(now time.Time) {
	p.noteInput(now)
	p.asking = false
}

// answerAway records "I'm away": idle until now, away from now on.
func (p *presenceTracker) answerAway(now time.Time) []models.IdlePeriod {
	if !p.asking || p.away {
		return nil
	}
	p.asking = false
	p.noteInput(now)
	out := p.closeIdle(nil, now)
	return p.startAway(out, now, AwayReasonBreak, now, now.Add(awayGrace))
}

// tookReturn reports, once, that the user just came back from an away period
// and how long it lasted.
func (p *presenceTracker) tookReturn() (time.Time, time.Duration, bool) {
	if p.returnedAt.IsZero() {
		return time.Time{}, 0, false
	}
	at, d := p.returnedAt, p.returnedFor
	p.returnedAt, p.returnedFor = time.Time{}, 0
	return at, d, true
}

// openPeriod is the locked or away period still open, to keep across a
// restart, or nil.
func (p *presenceTracker) openPeriod() *openPresence {
	switch {
	case p.away:
		return &openPresence{Name: PeriodAway, Start: p.awayStart, Reason: p.awayReason}
	case p.locked:
		return &openPresence{Name: PeriodLocked, Start: p.lockStart}
	}
	return nil
}

// resume picks up a locked or away period the agent was in when it stopped
// (an update, a crash, a reboot), so coming back closes that same period
// instead of it staying open as the end of the day. One older than
// maxResumeAge is left as it is. Coming back only after working hours (the
// next morning, say) is still the end of that day: the server decides that
// from the working hours, which the agent does not know.
func (p *presenceTracker) resume(st openPresence, now time.Time) bool {
	if st.Start.IsZero() || st.Start.After(now) || now.Sub(st.Start) > maxResumeAge {
		return false
	}
	switch st.Name {
	case PeriodAway:
		reason := st.Reason
		if reason == "" {
			reason = AwayReasonNoResponse
		}
		p.away, p.awayStart, p.awayReason, p.awaySent = true, st.Start, reason, time.Time{}
		p.awayFloor, p.awayLocked = st.Start, false
		// The last input the OS reports may be from before the restart; only a
		// newer one is the user coming back.
		p.lastInput = st.Start
		return true
	case PeriodLocked:
		p.locked, p.lockStart, p.lockSent = true, st.Start, time.Time{}
		return true
	}
	return false
}

// observe advances the tracker to now and returns the periods to report.
func (p *presenceTracker) observe(now time.Time, locked bool) []models.IdlePeriod {
	var out []models.IdlePeriod

	// A long gap means the machine slept (or the process froze). Idle time must
	// not stretch across it, and coming back counts as the user being present.
	// A locked or away period is left open on purpose: a machine that slept
	// while nobody was there was still unattended, and waking it (often on a
	// timer) is not the user coming back.
	if now.Sub(p.lastTick) > suspendGap {
		out = p.closeIdle(out, p.lastTick)
		p.asking = false
		if !p.away {
			p.noteInput(now)
		}
	}
	p.lastTick = now

	if p.away {
		var back bool
		out, back = p.observeAway(out, now, locked)
		if !back {
			return out
		}
	}

	if locked && !p.locked {
		out = p.closeIdle(out, now)
		p.asking = false
		p.locked, p.lockStart, p.lockSent = true, now, now
		out = appendOpen(out, PeriodLocked, p.lockStart, now, "")
	} else if !locked && p.locked {
		out = p.closeLocked(out, now, false)
		p.noteInput(now) // unlocking is the user coming back: restart the idle clock
	}

	if !p.locked {
		if p.idle && p.lastInput.Sub(p.idleStart) > inputJitter {
			out = p.closeIdle(out, p.lastInput)
		}
		if !p.idle && now.Sub(p.lastInput) >= p.threshold {
			p.idle, p.idleStart, p.idleSent = true, p.lastInput, time.Time{}
		}
		out = p.observePrompt(out, now)
	}

	if p.idle && (p.idleSent.IsZero() || now.Sub(p.idleSent) >= progressInterval) {
		out = appendPeriod(out, PeriodIdle, p.idleStart, now)
		p.idleSent = now
	}
	if p.locked && (p.lockSent.IsZero() || now.Sub(p.lockSent) >= progressInterval) {
		out = appendOpen(out, PeriodLocked, p.lockStart, now, "")
		p.lockSent = now
	}

	return out
}

// observeAway handles an away period: it ends at the first input after it,
// or when the screen is unlocked; meanwhile it is re-reported as open.
// back is true when the user just came back and observe should go on.
func (p *presenceTracker) observeAway(out []models.IdlePeriod, now time.Time, locked bool) ([]models.IdlePeriod, bool) {
	var backAt time.Time
	switch {
	case locked:
		p.awayLocked = true
	case p.awayLocked:
		backAt = now // unlocked
	case p.lastInput.Sub(p.awayFloor) > inputJitter:
		backAt = p.lastInput
	}

	if backAt.IsZero() {
		if p.awaySent.IsZero() || now.Sub(p.awaySent) >= progressInterval {
			out = appendOpen(out, PeriodAway, p.awayStart, now, p.awayReason)
			p.awaySent = now
		}
		return out, false
	}

	out = p.closeAway(out, backAt, false)
	p.noteInput(backAt)
	return out, true
}

// observePrompt asks for the popup once the user has been without input for
// prompt.After, and settles it: input means they are back, no answer within
// prompt.Respond of it appearing means they were away since their last input.
func (p *presenceTracker) observePrompt(out []models.IdlePeriod, now time.Time) []models.IdlePeriod {
	if p.asking {
		switch {
		case p.lastInput.Sub(p.askedFor) > inputJitter:
			p.asking = false // input: the user is back
		case p.shownAt.IsZero():
			if now.Sub(p.askedAt) >= promptShowTimeout {
				p.asking = false // never appeared
			}
		case now.Sub(p.shownAt) >= p.prompt.Respond:
			p.asking = false
			out = p.closeIdle(out, now)
			out = p.startAway(out, p.askedFor, AwayReasonNoResponse, now, now)
		}
		return out
	}

	if p.prompt.Enabled && p.prompt.After > 0 && now.Sub(p.lastInput) >= p.prompt.After &&
		!p.lastInput.Equal(p.askedFor) {
		p.asking, p.askedFor, p.askedAt, p.shownAt = true, p.lastInput, now, time.Time{}
	}
	return out
}

func (p *presenceTracker) startAway(out []models.IdlePeriod, start time.Time, reason string, now, floor time.Time) []models.IdlePeriod {
	p.away, p.awayStart, p.awayReason, p.awaySent = true, start, reason, now
	p.awayFloor, p.awayLocked = floor, false
	return appendOpen(out, PeriodAway, start, now, reason)
}

// close ends any open period at now (service shutdown). A locked or away
// period stays open: the user did not come back.
func (p *presenceTracker) close(now time.Time) []models.IdlePeriod {
	p.asking = false
	out := p.closeIdle(nil, now)
	out = p.closeLocked(out, now, true)
	return p.closeAway(out, now, true)
}

func (p *presenceTracker) closeIdle(out []models.IdlePeriod, end time.Time) []models.IdlePeriod {
	if !p.idle {
		return out
	}
	out = appendPeriod(out, PeriodIdle, p.idleStart, end)
	p.idle, p.idleStart, p.idleSent = false, time.Time{}, time.Time{}
	return out
}

func (p *presenceTracker) closeLocked(out []models.IdlePeriod, end time.Time, open bool) []models.IdlePeriod {
	if !p.locked {
		return out
	}
	out = appendState(out, PeriodLocked, p.lockStart, end, open, "")
	p.locked, p.lockStart, p.lockSent = false, time.Time{}, time.Time{}
	return out
}

func (p *presenceTracker) closeAway(out []models.IdlePeriod, end time.Time, open bool) []models.IdlePeriod {
	if !p.away {
		return out
	}
	if end.Before(p.awayStart) {
		end = p.awayStart
	}
	out = appendState(out, PeriodAway, p.awayStart, end, open, p.awayReason)
	if !open {
		p.returnedAt, p.returnedFor = end, end.Sub(p.awayStart)
	}
	p.away, p.awayStart, p.awayReason, p.awaySent = false, time.Time{}, "", time.Time{}
	p.awayFloor, p.awayLocked = time.Time{}, false
	return out
}

// appendPeriod adds a closed period at whole-second precision, skipping empty ones.
func appendPeriod(out []models.IdlePeriod, name string, start, end time.Time) []models.IdlePeriod {
	return appendState(out, name, start, end, false, "")
}

// appendOpen adds a locked or away period the user has not come back from.
func appendOpen(out []models.IdlePeriod, name string, start, end time.Time, reason string) []models.IdlePeriod {
	return appendState(out, name, start, end, true, reason)
}

func appendState(out []models.IdlePeriod, name string, start, end time.Time, open bool, reason string) []models.IdlePeriod {
	period := models.IdlePeriod{
		Name:      name,
		StartTime: start.Truncate(time.Second),
		EndTime:   end.Truncate(time.Second),
		Open:      open,
		Reason:    reason,
	}
	if period.StartTime.IsZero() {
		return out
	}
	if period.EndTime.Before(period.StartTime) {
		return out
	}
	return append(out, period)
}
