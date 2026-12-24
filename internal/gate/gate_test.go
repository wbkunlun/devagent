package gate

import (
	"testing"
	"time"
)

func TestWindowOpenTable(t *testing.T) {
	w := Window{StartHM: 1830, EndHM: 900, WeekendOpen: true}
	// 2026-12-24 is a Thursday; 2026-12-26 is a Saturday.
	thu := time.Thursday
	cases := []struct {
		name string
		at   *FakeClock
		want bool
	}{
		{"weekday 12:00 closed", FakeAt(2026, 12, 24, 12, 0), false},
		{"weekday 18:29 closed", FakeAt(2026, 12, 24, 18, 29), false},
		{"weekday 18:30 open", FakeAt(2026, 12, 24, 18, 30), true},
		{"weekday 23:59 open", FakeAt(2026, 12, 24, 23, 59), true},
		{"weekday 00:00 open", FakeAt(2026, 12, 24, 0, 0), true},
		{"weekday 08:59 open", FakeAt(2026, 12, 24, 8, 59), true},
		{"weekday 09:00 closed", FakeAt(2026, 12, 24, 9, 0), false},
		{"saturday midday open (weekend)", FakeAt(2026, 12, 26, 12, 0), true},
		{"sunday midday open (weekend)", FakeAt(2026, 12, 27, 12, 0), true},
	}
	if time.Date(2026, 12, 24, 0, 0, 0, 0, time.UTC).Weekday() != thu {
		t.Fatalf("fixture assumption broken: 2026-12-24 is not Thursday")
	}
	for _, c := range cases {
		if got := w.Open(c.at, false); got != c.want {
			t.Errorf("%s: got %v want %v", c.name, got, c.want)
		}
	}
	if !w.Open(FakeAt(2026, 12, 24, 12, 0), true) {
		t.Errorf("force must open the window")
	}
}

func TestWindowVariants(t *testing.T) {
	wNoWeekend := Window{StartHM: 1830, EndHM: 900, WeekendOpen: false}
	if wNoWeekend.Open(FakeAt(2026, 12, 26, 12, 0), false) {
		t.Errorf("weekend must stay closed when WeekendOpen=false")
	}
	day := Window{StartHM: 900, EndHM: 1200}
	if !day.Open(FakeAt(2026, 12, 24, 9, 0), false) {
		t.Errorf("same-day window: 09:00 should be open")
	}
	if !day.Open(FakeAt(2026, 12, 24, 11, 59), false) {
		t.Errorf("same-day window: 11:59 should be open")
	}
	if day.Open(FakeAt(2026, 12, 24, 12, 0), false) {
		t.Errorf("same-day window: 12:00 should be closed")
	}
	if !(Window{}).Open(FakeAt(2026, 12, 24, 3, 0), false) {
		t.Errorf("zero window should always be open")
	}
}

func TestPolicies(t *testing.T) {
	fp := FreePolicy{}
	if fp.ID() != "free" {
		t.Errorf("free policy id = %q", fp.ID())
	}
	if d := fp.Decide(FakeAt(2026, 12, 24, 12, 0), Snapshot{Pending: 3}, false); !d.Allow || d.Policy != "free" {
		t.Errorf("free policy must always allow, got %+v", d)
	}
	wp := WindowPolicy{W: Window{StartHM: 1830, EndHM: 900, WeekendOpen: true}}
	if wp.ID() != "window" {
		t.Errorf("window policy id = %q", wp.ID())
	}
	if d := wp.Decide(FakeAt(2026, 12, 24, 12, 0), Snapshot{}, false); d.Allow || d.Reason == "" {
		t.Errorf("window policy should deny at midday, got %+v", d)
	}
	if d := wp.Decide(FakeAt(2026, 12, 24, 20, 0), Snapshot{}, false); !d.Allow {
		t.Errorf("window policy should allow in the evening, got %+v", d)
	}
	if d := wp.Decide(FakeAt(2026, 12, 24, 12, 0), Snapshot{}, true); !d.Allow {
		t.Errorf("window policy force should allow, got %+v", d)
	}
}

func TestFakeClock(t *testing.T) {
	c := NewFakeClock(time.Date(2026, 12, 24, 12, 0, 0, 0, time.UTC))
	if c.Now().Year() != 2026 {
		t.Errorf("unexpected fake clock time")
	}
	c.T = c.T.Add(time.Hour)
	if c.Now().Hour() != 13 {
		t.Errorf("fake clock must be mutable")
	}
	if FakeAt(2026, 12, 24, 5, 30).Now().Minute() != 30 {
		t.Errorf("FakeAt minute mismatch")
	}
}

func TestEqualNonZeroWindowIsClosed(t *testing.T) {
	w := Window{StartHM: 900, EndHM: 900}
	if w.Open(FakeAt(2026, 12, 24, 9, 0), false) {
		t.Errorf("equal non-zero window must be closed")
	}
}
