// Package queue owns the ticket lifecycle. Every state transition goes
// through this package (Claim/Done/Fail/Changed/Park + the auto-park during
// Load); nothing else moves ticket files between state directories.
package queue

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"syscall"
	"time"

	"github.com/wbkunlun/devagent/internal/executor"
	"github.com/wbkunlun/devagent/internal/state"
	"github.com/wbkunlun/devagent/internal/ticket"
)

// ErrLocked is returned by Lock when another holder owns the lock.
var ErrLocked = errors.New("queue: lock already held")

var stateDirs = []string{"pending", "work", "done", "failed", "failed-archive", "paused", "changed", "reports"}

// Queue is the ticket queue rooted at Root.
type Queue struct {
	Root  string
	Clock func() time.Time
	Audit *state.Audit
}

// Open creates the queue directory layout and returns the queue.
func Open(root string, clk func() time.Time, audit *state.Audit) (*Queue, error) {
	if root == "" {
		return nil, errors.New("queue: empty root")
	}
	if clk == nil {
		return nil, errors.New("queue: nil clock")
	}
	for _, d := range stateDirs {
		if err := os.MkdirAll(filepath.Join(root, d), 0o755); err != nil {
			return nil, err
		}
	}
	return &Queue{Root: root, Clock: clk, Audit: audit}, nil
}

func (q *Queue) dir(name string) string { return filepath.Join(q.Root, name) }

// WorkDir returns the per-ticket scratch directory under work/.
func (q *Queue) WorkDir(slug string) string { return filepath.Join(q.dir("work"), slug) }

// ReportsDir returns the reports directory.
func (q *Queue) ReportsDir() string { return q.dir("reports") }

func (q *Queue) audit(ev string, data map[string]any) {
	if q.Audit != nil {
		_, _ = q.Audit.Append(ev, data, q.Clock())
	}
}

// CountPending counts pending ticket files without parsing them.
func (q *Queue) CountPending() (int, error) {
	entries, err := os.ReadDir(q.dir("pending"))
	if err != nil {
		return 0, err
	}
	n := 0
	for _, e := range entries {
		if !e.IsDir() && strings.HasSuffix(e.Name(), ".md") {
			n++
		}
	}
	return n, nil
}

// FreshnessSkip reports whether any pending ticket was written within d of
// now — a recently written file may be a half-finished write.
func (q *Queue) FreshnessSkip(d time.Duration) bool {
	if d <= 0 {
		return false
	}
	entries, err := os.ReadDir(q.dir("pending"))
	if err != nil {
		return false
	}
	now := q.Clock()
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".md") {
			continue
		}
		info, err := e.Info()
		if err != nil {
			continue
		}
		if dt := now.Sub(info.ModTime()); dt >= 0 && dt < d {
			return true
		}
	}
	return false
}

// Load parses and lints every pending ticket. Tickets with ERROR issues (or a
// parse error) are parked into paused/ with a .reason file and an audit event,
// so a malformed ticket can never enter the queue.
func (q *Queue) Load() ([]*ticket.Ticket, error) {
	entries, err := os.ReadDir(q.dir("pending"))
	if err != nil {
		return nil, err
	}
	var names []string
	for _, e := range entries {
		if !e.IsDir() && strings.HasSuffix(e.Name(), ".md") {
			names = append(names, e.Name())
		}
	}
	sort.Strings(names)

	var out []*ticket.Ticket
	for _, name := range names {
		path := filepath.Join(q.dir("pending"), name)
		t, perr := ticket.Parse(path)
		if perr != nil {
			if perr := q.parkPending(name, "parse error: "+perr.Error()); perr != nil {
				q.audit("bad_ticket_park_failed", map[string]any{"file": name, "error": perr.Error()})
			}
			continue
		}
		issues := t.Validate()
		if ticket.HasErrors(issues) {
			var msgs []string
			for _, is := range issues {
				if is.Severity == ticket.SeverityError {
					msgs = append(msgs, is.Rule+": "+is.Msg)
				}
			}
			if perr := q.parkPending(name, "lint: "+strings.Join(msgs, "; ")); perr != nil {
				q.audit("bad_ticket_park_failed", map[string]any{"file": name, "error": perr.Error()})
			}
			continue
		}
		out = append(out, t)
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Priority != out[j].Priority {
			return out[i].Priority < out[j].Priority
		}
		if !out[i].Created.Equal(out[j].Created) {
			return out[i].Created.Before(out[j].Created)
		}
		return out[i].Slug < out[j].Slug
	})
	return out, nil
}

// RecoverWork moves leftover ticket files from work/ back to pending/.
// A ticket can be left behind in work/ if a previous run crashed or an archive
// rename failed; the next locked round reclaims them instead of losing them.
func (q *Queue) RecoverWork() (int, error) {
	entries, err := os.ReadDir(q.dir("work"))
	if err != nil {
		return 0, err
	}
	n := 0
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".md") {
			continue
		}
		src := filepath.Join(q.dir("work"), e.Name())
		dst := filepath.Join(q.dir("pending"), e.Name())
		if err := os.Rename(src, dst); err != nil {
			return n, err
		}
		q.audit("work_recovered", map[string]any{"file": e.Name()})
		n++
	}
	return n, nil
}

func (q *Queue) parkPending(name, reason string) error {
	src := filepath.Join(q.dir("pending"), name)
	dst := filepath.Join(q.dir("paused"), name)
	if err := os.Rename(src, dst); err != nil {
		return err
	}
	_ = os.WriteFile(dst+".reason", []byte(reason+"\n"), 0o644)
	q.audit("bad_ticket_parked", map[string]any{"file": name, "reason": reason})
	return nil
}

// baseName returns the ticket's file name in the queue directories.
func (q *Queue) baseName(t *ticket.Ticket) (string, error) {
	if t == nil || t.FilePath == "" {
		return "", errors.New("queue: ticket has no FilePath")
	}
	return filepath.Base(t.FilePath), nil
}

// Claim moves a ticket from pending/ to work/.
func (q *Queue) Claim(t *ticket.Ticket) error { return q.move(t, "pending", "work", "claim", nil) }

// Done archives a ticket into done/.
func (q *Queue) Done(t *ticket.Ticket, r executor.ExecResult) error {
	return q.archive(t, "done", r, "")
}

// Fail archives a ticket into failed/.
func (q *Queue) Fail(t *ticket.Ticket, r executor.ExecResult) error {
	return q.archive(t, "failed", r, "")
}

// Changed archives a ticket into changed/ (review requested changes).
func (q *Queue) Changed(t *ticket.Ticket, r executor.ExecResult, reason string) error {
	return q.archive(t, "changed", r, reason)
}

// Park moves a ticket from work/ to paused/ with a reason file.
func (q *Queue) Park(t *ticket.Ticket, reason string) error {
	return q.move(t, "work", "paused", "archive", map[string]any{"reason": reason})
}

func (q *Queue) archive(t *ticket.Ticket, dest string, r executor.ExecResult, reason string) error {
	return q.move(t, "work", dest, "archive", map[string]any{
		"dest":        dest,
		"done":        r.Done,
		"commit_sha":  r.CommitSHA,
		"push_status": r.PushStatus,
		"verify_runs": r.VerifyRuns,
		"reason":      reason,
	})
}

func (q *Queue) move(t *ticket.Ticket, from, to, ev string, extra map[string]any) error {
	name, err := q.baseName(t)
	if err != nil {
		return err
	}
	src := filepath.Join(q.dir(from), name)
	dst := filepath.Join(q.dir(to), name)
	if err := os.Rename(src, dst); err != nil {
		return fmt.Errorf("queue: %s %s: %w", from, to, err)
	}
	if ev == "archive" && to == "paused" {
		reason, _ := extra["reason"].(string)
		_ = os.WriteFile(dst+".reason", []byte(reason+"\n"), 0o644)
	}
	data := map[string]any{"slug": t.Slug, "from": from, "to": to}
	for k, v := range extra {
		data[k] = v
	}
	q.audit(ev, data)
	return nil
}

func (q *Queue) findFile(dir, slug string) (string, bool) {
	entries, err := os.ReadDir(q.dir(dir))
	if err != nil {
		return "", false
	}
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".md") {
			continue
		}
		if ticket.SlugFromFilename(e.Name()) == slug {
			return e.Name(), true
		}
	}
	return "", false
}

// RequeueFailed moves failed/<slug>.md back to pending/ (a triage requeue).
func (q *Queue) RequeueFailed(slug string) error {
	name, ok := q.findFile("failed", slug)
	if !ok {
		return fmt.Errorf("queue: no failed ticket with slug %q", slug)
	}
	if err := os.Rename(filepath.Join(q.dir("failed"), name), filepath.Join(q.dir("pending"), name)); err != nil {
		return err
	}
	q.audit("triage_requeue", map[string]any{"slug": slug, "file": name})
	return nil
}

// ArchiveFailed moves failed/<slug>.md into failed-archive/<YYYY-MM-DD>/.
func (q *Queue) ArchiveFailed(slug string) error {
	name, ok := q.findFile("failed", slug)
	if !ok {
		return fmt.Errorf("queue: no failed ticket with slug %q", slug)
	}
	day := q.Clock().Format("2006-01-02")
	dstDir := filepath.Join(q.dir("failed-archive"), day)
	if err := os.MkdirAll(dstDir, 0o755); err != nil {
		return err
	}
	if err := os.Rename(filepath.Join(q.dir("failed"), name), filepath.Join(dstDir, name)); err != nil {
		return err
	}
	q.audit("triage_archive", map[string]any{"slug": slug, "file": name, "day": day})
	return nil
}

// Lock takes an exclusive non-blocking flock on <dir>/.lock. A second caller
// gets ErrLocked; the returned release function is idempotent.
func Lock(dir string) (func(), error) {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(filepath.Join(dir, ".lock"), os.O_CREATE|os.O_RDWR, 0o644)
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		_ = f.Close()
		if errors.Is(err, syscall.EWOULDBLOCK) || errors.Is(err, syscall.EAGAIN) {
			return nil, ErrLocked
		}
		return nil, err
	}
	released := false
	release := func() {
		if released {
			return
		}
		released = true
		_ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
		_ = f.Close()
	}
	return release, nil
}
