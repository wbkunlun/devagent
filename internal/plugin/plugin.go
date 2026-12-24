// Package plugin defines the feature-gated integration points. Everything is
// OFF by default: the skeleton binary contains no plugin implementation, only
// interfaces and stubs. Enabling a plugin is an explicit, auditable choice.
package plugin

import (
	"context"
	"errors"
)

// Plugin names.
const (
	DPMS  = "dpms"
	Wecom = "wecom"
	VCS   = "vcs"
	Cron  = "cron"
)

var known = []string{DPMS, Wecom, VCS, Cron}

// ErrDisabled is returned by every stub in the skeleton.
var ErrDisabled = errors.New("plugin: disabled in skeleton")

// ErrUnknown is returned for an unknown plugin name.
var ErrUnknown = errors.New("plugin: unknown name")

// Registry tracks which feature gates are enabled. Default: all off.
type Registry struct {
	enabled map[string]bool
}

// NewRegistry returns a registry with every plugin disabled.
func NewRegistry() *Registry {
	m := make(map[string]bool, len(known))
	for _, n := range known {
		m[n] = false
	}
	return &Registry{enabled: m}
}

// Enable turns a known plugin on explicitly.
func (r *Registry) Enable(name string) error {
	if _, ok := r.enabled[name]; !ok {
		return ErrUnknown
	}
	r.enabled[name] = true
	return nil
}

// Enabled reports whether a plugin is on.
func (r *Registry) Enabled(name string) bool { return r.enabled[name] }

// Names returns all known plugin names.
func (r *Registry) Names() []string {
	out := make([]string, len(known))
	copy(out, known)
	return out
}

// Notifier pushes human-facing notifications (e.g. WeCom).
type Notifier interface {
	Notify(ctx context.Context, title, body string) error
}

// StoryTracker binds a run to an external work-item system (e.g. DPMS).
type StoryTracker interface {
	EnsureStory(ctx context.Context, title string) (string, error)
}

// VCSClient pushes a branch (e.g. a Git hosting channel).
type VCSClient interface {
	Push(ctx context.Context, repo, branch string) error
}

// Scheduler triggers rounds (e.g. a cron wrapper).
type Scheduler interface {
	Schedule(fn func()) error
}

// StubNotifier / StubStoryTracker / StubVCS / StubScheduler are the skeleton
// stubs: every call returns ErrDisabled.
type StubNotifier struct{}

func (StubNotifier) Notify(context.Context, string, string) error { return ErrDisabled }

type StubStoryTracker struct{}

func (StubStoryTracker) EnsureStory(context.Context, string) (string, error) {
	return "", ErrDisabled
}

type StubVCS struct{}

func (StubVCS) Push(context.Context, string, string) error { return ErrDisabled }

type StubScheduler struct{}

func (StubScheduler) Schedule(func()) error { return ErrDisabled }
