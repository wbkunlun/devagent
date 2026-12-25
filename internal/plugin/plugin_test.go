package plugin

import (
	"context"
	"errors"
	"testing"
)

func TestRegistryDefaultsAllOff(t *testing.T) {
	r := NewRegistry()
	names := r.Names()
	if len(names) != 3 {
		t.Fatalf("names = %v", names)
	}
	for _, n := range names {
		if r.Enabled(n) {
			t.Errorf("plugin %s must be off by default", n)
		}
	}
	if r.Enabled("nope") {
		t.Errorf("unknown plugin must be disabled")
	}
	if err := r.Enable("nope"); !errors.Is(err, ErrUnknown) {
		t.Errorf("enable unknown err = %v", err)
	}
	if err := r.Enable(Wecom); err != nil {
		t.Fatal(err)
	}
	if !r.Enabled(Wecom) {
		t.Errorf("wecom should be enabled now")
	}
	// Names returns a copy (mutating it can't affect the registry).
	names[0] = "mutated"
	if r.Names()[0] == "mutated" {
		t.Errorf("Names must return a copy")
	}
}

func TestStubsAreDisabled(t *testing.T) {
	ctx := context.Background()
	if err := (StubNotifier{}).Notify(ctx, "t", "b"); !errors.Is(err, ErrDisabled) {
		t.Errorf("notifier err = %v", err)
	}
	if _, err := (StubStoryTracker{}).EnsureStory(ctx, "t"); !errors.Is(err, ErrDisabled) {
		t.Errorf("story tracker err = %v", err)
	}
	if err := (StubVCS{}).Push(ctx, "repo", "branch"); !errors.Is(err, ErrDisabled) {
		t.Errorf("vcs err = %v", err)
	}
	if err := (StubScheduler{}).Schedule(func() {}); !errors.Is(err, ErrDisabled) {
		t.Errorf("scheduler err = %v", err)
	}
	// Interface satisfaction.
	var _ Notifier = StubNotifier{}
	var _ StoryTracker = StubStoryTracker{}
	var _ VCSClient = StubVCS{}
	var _ Scheduler = StubScheduler{}
}
