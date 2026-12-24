// Package gate decides whether a runner round may proceed.
//
// Historically (烛龙) the decision was a fixed "night window". In devagent the
// gate is a pluggable Policy: the default FreePolicy lets the runtime or the
// caller decide freely when to work, while WindowPolicy keeps the old
// config-driven time window available for people who want it.
package gate

import "time"

// Clock is the single source of "now" for scheduling decisions. Everything
// that needs time takes a Clock (or a derived func) so replay is deterministic.
type Clock interface {
	Now() time.Time
}

// FakeClock is a deterministic Clock for tests and replay.
type FakeClock struct {
	T time.Time
}

func (f *FakeClock) Now() time.Time { return f.T }

// NewFakeClock builds a FakeClock at the given moment.
func NewFakeClock(t time.Time) *FakeClock { return &FakeClock{T: t} }

// FakeAt builds a FakeClock in UTC from calendar fields (deterministic across
// machines and time zones).
func FakeAt(year int, month time.Month, day, hour, minute int) *FakeClock {
	return &FakeClock{T: time.Date(year, month, day, hour, minute, 0, 0, time.UTC)}
}

// Window is a config-driven time window in HHMM form. A window whose start is
// greater than its end crosses midnight (e.g. 1830 → 900). Both zero means
// "always open".
type Window struct {
	StartHM     int
	EndHM       int
	WeekendOpen bool
}

// Open reports whether the window is open at the clock's current time.
// force bypasses the window entirely (manual override). It is a pure function
// of the injected clock, so table-driven tests can assert any HHMM/DOW combo.
func (w Window) Open(c Clock, force bool) bool {
	if force {
		return true
	}
	if w.StartHM == 0 && w.EndHM == 0 {
		return true
	}
	if w.StartHM == w.EndHM {
		return false
	}
	t := c.Now()
	if w.WeekendOpen {
		switch t.Weekday() {
		case time.Saturday, time.Sunday:
			return true
		}
	}
	hm := t.Hour()*100 + t.Minute()
	if w.StartHM < w.EndHM {
		return hm >= w.StartHM && hm < w.EndHM
	}
	return hm >= w.StartHM || hm < w.EndHM
}

// Snapshot is the state a policy may inspect when deciding.
type Snapshot struct {
	Pending int
	Now     time.Time
}

// Decision is the outcome of a policy evaluation.
type Decision struct {
	Allow  bool
	Reason string
	Policy string
}

// Policy is the "free decision" abstraction: a policy says whether a round
// may proceed right now and why. FreePolicy is the default.
type Policy interface {
	ID() string
	Decide(c Clock, s Snapshot, force bool) Decision
}

// FreePolicy is the default: no clock restriction at all. The runtime is free
// to run whenever it is invoked (manual trigger, loop, scheduler, plugin…).
type FreePolicy struct{}

func (FreePolicy) ID() string { return "free" }

func (FreePolicy) Decide(_ Clock, _ Snapshot, _ bool) Decision {
	return Decision{Allow: true, Reason: "free schedule", Policy: "free"}
}

// WindowPolicy optionally enforces the legacy time window.
type WindowPolicy struct {
	W Window
}

func (WindowPolicy) ID() string { return "window" }

func (p WindowPolicy) Decide(c Clock, _ Snapshot, force bool) Decision {
	if p.W.Open(c, force) {
		return Decision{Allow: true, Reason: "window open", Policy: "window"}
	}
	return Decision{Allow: false, Reason: "outside window", Policy: "window"}
}

// Trigger attributes a runner round to its caller (argv + caller chain).
type Trigger struct {
	Argv        []string
	CallerChain string
}
