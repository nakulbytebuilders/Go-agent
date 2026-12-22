package input

import (
	"testing"
	"time"

	"github.com/monitoring-agent/agent/internal/models"
)

// In these tests the last input is at t0 (10:00 in the plan), the popup is
// asked for 5 minutes later and has 2 minutes to be answered.
var testPrompt = promptSettings{Enabled: true, After: 5 * time.Minute, Respond: 2 * time.Minute}

func promptTracker() *presenceTracker {
	p := newPresenceTracker(IdleThreshold, t0)
	p.setPrompt(testPrompt)
	return p
}

// askAndShow runs the tracker until it asks for the popup and reports it on
// screen at that moment.
func askAndShow(t *testing.T, p *presenceTracker) time.Time {
	t.Helper()
	asked := t0.Add(testPrompt.After)
	run(p, t0, asked.Add(-time.Second), false)
	if want, _ := p.wantsPrompt(); want {
		t.Fatal("popup asked for before the time")
	}
	p.observe(asked, false)
	want, since := p.wantsPrompt()
	if !want || !since.Equal(t0) {
		t.Fatalf("popup must be asked for at %s about the input at t0, got want=%v since=%s", asked, want, since)
	}
	p.promptShown(asked)
	return asked
}

func findPeriods(periods []models.IdlePeriod, name string) []models.IdlePeriod {
	var out []models.IdlePeriod
	for _, period := range periods {
		if period.Name == name {
			out = append(out, period)
		}
	}
	return out
}

func TestStillWorkingKeepsTheStretchIdle(t *testing.T) {
	p := promptTracker()
	asked := askAndShow(t, p)

	click := asked.Add(time.Minute)
	run(p, asked, click, false)
	p.answerWorking(click)
	got := p.observe(click.Add(time.Second), false)

	idle := findPeriods(got, PeriodIdle)
	if len(idle) != 1 || !idle[0].StartTime.Equal(t0) || !idle[0].EndTime.Equal(click) {
		t.Fatalf("idle must run from the last input to the click, got %+v", got)
	}
	if want, _ := p.wantsPrompt(); want {
		t.Fatal("the popup must go once answered")
	}
	if len(findPeriods(run(p, click, click.Add(10*time.Minute), false), PeriodAway)) != 0 {
		t.Fatal("no away period expected")
	}
}

func TestInputWithoutAnsweringClosesThePopup(t *testing.T) {
	p := promptTracker()
	asked := askAndShow(t, p)

	typed := asked.Add(30 * time.Second)
	run(p, asked, typed, false)
	p.noteInput(typed)
	p.observe(typed.Add(time.Second), false)

	if want, _ := p.wantsPrompt(); want {
		t.Fatal("typing must take the popup away")
	}
	if got := run(p, typed.Add(time.Second), typed.Add(3*time.Minute), false); len(findPeriods(got, PeriodAway)) != 0 {
		t.Fatalf("no away period expected, got %+v", got)
	}
}

func TestImAwayStartsAtTheClickAndEndsAtTheReturn(t *testing.T) {
	p := promptTracker()
	asked := askAndShow(t, p)

	click := asked.Add(time.Minute)
	run(p, asked, click, false)
	got := p.answerAway(click)
	if idle := findPeriods(got, PeriodIdle); len(idle) != 1 || !idle[0].EndTime.Equal(click) {
		t.Fatalf("idle must end at the click, got %+v", got)
	}
	away := findPeriods(got, PeriodAway)
	if len(away) != 1 || !away[0].StartTime.Equal(click) || !away[0].Open || away[0].Reason != AwayReasonBreak {
		t.Fatalf("an open break must start at the click, got %+v", got)
	}

	// Letting go of the mouse right after the click is not coming back.
	p.noteInput(click.Add(10 * time.Second))
	progress := run(p, click, click.Add(85*time.Minute), false)
	for _, period := range progress {
		if period.Name != PeriodAway || !period.Open || !period.StartTime.Equal(click) {
			t.Fatalf("only open progress reports of the break expected, got %+v", period)
		}
	}

	back := click.Add(85*time.Minute + 10*time.Second)
	run(p, click.Add(85*time.Minute), back, false)
	p.noteInput(back)
	closing := p.observe(back.Add(time.Second), false)
	away = findPeriods(closing, PeriodAway)
	if len(away) != 1 || away[0].Open || !away[0].EndTime.Equal(back) {
		t.Fatalf("the break must close at the first input, got %+v", closing)
	}
	if at, d, ok := p.tookReturn(); !ok || !at.Equal(back) || d != back.Sub(click) {
		t.Fatalf("the return must be reported once, got %s %s %v", at, d, ok)
	}
	if _, _, ok := p.tookReturn(); ok {
		t.Fatal("the return must be reported only once")
	}
}

func TestNoAnswerIsAwayFromTheLastInput(t *testing.T) {
	p := promptTracker()
	asked := askAndShow(t, p)

	run(p, asked, asked.Add(testPrompt.Respond-time.Second), false)
	if want, _ := p.wantsPrompt(); !want {
		t.Fatal("the popup must stay until the time to answer is up")
	}
	timeout := asked.Add(testPrompt.Respond)
	got := p.observe(timeout, false)

	away := findPeriods(got, PeriodAway)
	if len(away) != 1 || !away[0].StartTime.Equal(t0) || !away[0].Open || away[0].Reason != AwayReasonNoResponse {
		t.Fatalf("an open away period must start at the last input, got %+v", got)
	}
	if want, _ := p.wantsPrompt(); want {
		t.Fatal("the popup must go when the time is up")
	}

	back := timeout.Add(83 * time.Minute)
	run(p, timeout, back, false)
	p.noteInput(back)
	closing := p.observe(back.Add(time.Second), false)
	away = findPeriods(closing, PeriodAway)
	if len(away) != 1 || away[0].Open || !away[0].StartTime.Equal(t0) || !away[0].EndTime.Equal(back) {
		t.Fatalf("away must close at the return, got %+v", closing)
	}

	// Back to normal: idle starts again from the return.
	got = run(p, back.Add(time.Second), back.Add(IdleThreshold), false)
	if idle := findPeriods(got, PeriodIdle); len(idle) != 1 || !idle[0].StartTime.Equal(back) {
		t.Fatalf("idle must start from the return, got %+v", got)
	}
}

func TestTheTimeToAnswerRunsFromThePopupAppearing(t *testing.T) {
	p := promptTracker()
	asked := t0.Add(testPrompt.After)
	run(p, t0, asked, false)

	shown := asked.Add(10 * time.Second) // slow to appear
	run(p, asked, shown, false)
	p.promptShown(shown)

	if got := run(p, shown, shown.Add(testPrompt.Respond-time.Second), false); len(findPeriods(got, PeriodAway)) != 0 {
		t.Fatalf("away too early, got %+v", got)
	}
	if got := p.observe(shown.Add(testPrompt.Respond), false); len(findPeriods(got, PeriodAway)) != 1 {
		t.Fatalf("away expected once the time to answer is up, got %+v", got)
	}
}

func TestAPopupThatNeverAppearsMarksNobodyAway(t *testing.T) {
	p := promptTracker()
	asked := t0.Add(testPrompt.After)
	run(p, t0, asked, false)
	p.promptFailed()

	got := run(p, asked, asked.Add(30*time.Minute), false)
	if len(findPeriods(got, PeriodAway)) != 0 {
		t.Fatalf("a popup that failed must not lead to away, got %+v", got)
	}
	if want, _ := p.wantsPrompt(); want {
		t.Fatal("a failed popup must not be asked for again for the same stretch")
	}
	if idle := findPeriods(got, PeriodIdle); len(idle) == 0 || !idle[0].StartTime.Equal(t0) {
		t.Fatalf("the stretch stays idle, got %+v", got)
	}

	// Silently never showing up counts as failing too.
	p = promptTracker()
	run(p, t0, asked, false)
	got = run(p, asked, asked.Add(30*time.Minute), false)
	if len(findPeriods(got, PeriodAway)) != 0 {
		t.Fatalf("a popup that never appeared must not lead to away, got %+v", got)
	}
}

func TestNoPopupWhenDisabledAndTakenBackWhenWorkingHoursEnd(t *testing.T) {
	p := newPresenceTracker(IdleThreshold, t0)
	run(p, t0, t0.Add(time.Hour), false)
	if want, _ := p.wantsPrompt(); want {
		t.Fatal("no popup without prompt settings")
	}

	p = promptTracker()
	asked := askAndShow(t, p)
	p.setPrompt(promptSettings{}) // hours over
	got := run(p, asked, asked.Add(10*time.Minute), false)
	if want, _ := p.wantsPrompt(); want || len(findPeriods(got, PeriodAway)) != 0 {
		t.Fatalf("the popup must go and nobody be away once asking stops, got want=%v %+v", want, got)
	}
}

func TestLockDuringThePopupIsLockedNotAway(t *testing.T) {
	p := promptTracker()
	asked := askAndShow(t, p)

	lockAt := asked.Add(time.Minute)
	run(p, asked, lockAt.Add(-time.Second), false)
	got := p.observe(lockAt, true)
	if want, _ := p.wantsPrompt(); want {
		t.Fatal("the popup must go when the screen locks")
	}
	if locked := findPeriods(got, PeriodLocked); len(locked) != 1 || !locked[0].Open || !locked[0].StartTime.Equal(lockAt) {
		t.Fatalf("an open locked period must start at the lock, got %+v", got)
	}
	got = run(p, lockAt, lockAt.Add(time.Hour), true)
	if len(findPeriods(got, PeriodAway)) != 0 {
		t.Fatalf("no away period while locked, got %+v", got)
	}

	unlock := lockAt.Add(time.Hour + time.Second)
	got = p.observe(unlock, false)
	if locked := findPeriods(got, PeriodLocked); len(locked) != 1 || locked[0].Open || !locked[0].EndTime.Equal(unlock) {
		t.Fatalf("unlocking closes the locked period, got %+v", got)
	}
}

func TestALockWhileAwayBelongsToTheAwayPeriod(t *testing.T) {
	p := promptTracker()
	asked := askAndShow(t, p)
	timeout := asked.Add(testPrompt.Respond)
	run(p, asked, timeout, false)

	// The OS locks the unattended screen ten minutes later.
	lockAt := timeout.Add(10 * time.Minute)
	got := run(p, timeout, lockAt, false)
	got = append(got, run(p, lockAt, lockAt.Add(time.Hour), true)...)
	if len(findPeriods(got, PeriodLocked)) != 0 {
		t.Fatalf("no separate locked period while away, got %+v", got)
	}

	unlock := lockAt.Add(time.Hour + time.Second)
	got = p.observe(unlock, false)
	away := findPeriods(got, PeriodAway)
	if len(away) != 1 || away[0].Open || !away[0].StartTime.Equal(t0) || !away[0].EndTime.Equal(unlock) {
		t.Fatalf("unlocking ends the away period that began at the last input, got %+v", got)
	}
}

func TestWakingAMachineWhileAwayIsNotComingBack(t *testing.T) {
	p := promptTracker()
	asked := askAndShow(t, p)
	timeout := asked.Add(testPrompt.Respond)
	run(p, asked, timeout, false)

	wake := timeout.Add(2 * time.Hour) // slept, woken by a timer
	got := p.observe(wake, false)
	away := findPeriods(got, PeriodAway)
	if len(away) != 1 || !away[0].Open {
		t.Fatalf("away must stay open across a sleep, got %+v", got)
	}
}

func TestStoppingKeepsLockedAndAwayOpen(t *testing.T) {
	p := promptTracker()
	asked := askAndShow(t, p)
	timeout := asked.Add(testPrompt.Respond)
	run(p, asked, timeout, false)

	got := p.close(timeout.Add(time.Minute))
	if away := findPeriods(got, PeriodAway); len(away) != 1 || !away[0].Open {
		t.Fatalf("stopping must leave the away period open, got %+v", got)
	}

	p = newPresenceTracker(IdleThreshold, t0)
	p.observe(t0.Add(time.Second), true)
	got = p.close(t0.Add(time.Minute))
	if locked := findPeriods(got, PeriodLocked); len(locked) != 1 || !locked[0].Open {
		t.Fatalf("stopping must leave the locked period open, got %+v", got)
	}
}

func TestResumeAfterRestartClosesTheSamePeriod(t *testing.T) {
	restart := t0.Add(20 * time.Minute)

	// Away when the agent was updated; the user comes back later.
	p := newPresenceTracker(IdleThreshold, restart)
	p.setPrompt(testPrompt)
	if !p.resume(openPresence{Name: PeriodAway, Start: t0, Reason: AwayReasonNoResponse}, restart) {
		t.Fatal("a recent away period must be resumed")
	}
	p.noteInput(t0.Add(-time.Minute)) // what the OS reports: input from before
	got := run(p, restart, restart.Add(5*time.Minute), false)
	if away := findPeriods(got, PeriodAway); len(away) == 0 || !away[0].StartTime.Equal(t0) || !away[0].Open {
		t.Fatalf("the resumed period must stay open until input, got %+v", got)
	}
	back := restart.Add(10 * time.Minute)
	run(p, restart.Add(5*time.Minute), back, false)
	p.noteInput(back)
	got = p.observe(back.Add(time.Second), false)
	if away := findPeriods(got, PeriodAway); len(away) != 1 || away[0].Open || !away[0].StartTime.Equal(t0) {
		t.Fatalf("input must close the resumed period, got %+v", got)
	}

	// Locked across a reboot: logging in again is coming back.
	p = newPresenceTracker(IdleThreshold, restart)
	p.resume(openPresence{Name: PeriodLocked, Start: t0}, restart)
	got = p.observe(restart.Add(time.Second), false)
	if locked := findPeriods(got, PeriodLocked); len(locked) != 1 || locked[0].Open || !locked[0].StartTime.Equal(t0) {
		t.Fatalf("an unlocked screen must close the resumed lock, got %+v", got)
	}

	// Too old: left alone.
	p = newPresenceTracker(IdleThreshold, restart)
	if p.resume(openPresence{Name: PeriodAway, Start: restart.Add(-maxResumeAge - time.Minute)}, restart) {
		t.Fatal("an old period must not be resumed")
	}
}

func TestOnlyOnePopupPerIdleStretch(t *testing.T) {
	p := promptTracker()
	asked := askAndShow(t, p)
	p.answerWorking(asked.Add(time.Second))
	p.observe(asked.Add(2*time.Second), false)

	// The next stretch without input asks again, after its own five minutes.
	next := asked.Add(time.Second)
	run(p, asked.Add(2*time.Second), next.Add(testPrompt.After-time.Second), false)
	if want, _ := p.wantsPrompt(); want {
		t.Fatal("asked again too early")
	}
	p.observe(next.Add(testPrompt.After), false)
	if want, since := p.wantsPrompt(); !want || !since.Equal(next) {
		t.Fatalf("the next stretch must be asked about, got want=%v since=%s", want, since)
	}
}
