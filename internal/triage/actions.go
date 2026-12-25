package triage

import (
	"context"
	"fmt"
	"time"

	"github.com/wbkunlun/devagent/internal/notify"
	"github.com/wbkunlun/devagent/internal/queue"
	"github.com/wbkunlun/devagent/internal/state"
)

// ActionDeps are the side-effect sinks for Apply.
type ActionDeps struct {
	Queue *queue.Queue
	Store *state.Store
	Audit *state.Audit
}

// Applied records what Apply did for one decision.
type Applied struct {
	FindingID string `json:"finding_id"`
	Op        string `json:"op"`
	Result    string `json:"result"`
}

// Apply executes triage decisions against the queue/store. requeue/archive
// move failed tickets, ack/reject record seen ids, and escalate/snooze are
// already handled by the engine (snooze lives in the store). Missing tickets
// are reported as noop, never an error, so one stale decision cannot abort a
// whole round.
func Apply(_ context.Context, deps ActionDeps, findings []Finding, decs []Decision) ([]Applied, error) {
	var out []Applied
	for _, d := range decs {
		res := "ok"
		switch d.Op {
		case "requeue":
			if deps.Queue != nil {
				if err := deps.Queue.RequeueFailed(d.FindingID); err != nil {
					res = "noop: " + err.Error()
				}
			} else {
				res = "noop: no queue"
			}
		case "archive":
			if deps.Queue != nil {
				if err := deps.Queue.ArchiveFailed(d.FindingID); err != nil {
					res = "noop: " + err.Error()
				}
			} else {
				res = "noop: no queue"
			}
		case "ack", "reject":
			if deps.Store != nil {
				deps.Store.MarkSeen(d.FindingID)
				if err := deps.Store.Save(); err != nil {
					res = "save_failed: " + err.Error()
				}
			} else {
				res = "noop: no store"
			}
		case "escalate", "snooze":
			res = "handled-by-engine"
		}
		if deps.Audit != nil && deps.Store != nil {
			_, _ = deps.Audit.Append("triage_applied", map[string]any{
				"op": d.Op, "finding_id": d.FindingID, "result": res, "by_rule": d.ByRule,
			}, deps.Store.Now())
		}
		out = append(out, Applied{FindingID: d.FindingID, Op: d.Op, Result: res})
	}
	return out, nil
}

// NotifyingEscalator wraps an Escalator and also writes the escalation to the
// outbox (the human-facing sink). A failed notification is non-fatal: the
// escalation (snooze + audit) already happened via Inner, so the round must
// not abort — the failure is traced via the optional audit sink instead.
type NotifyingEscalator struct {
	Inner  Escalator
	Outbox *notify.Outbox
	Audit  *state.Audit     // optional: record notify_failed
	Now    func() time.Time // optional: clock for the notify_failed audit
}

func (e *NotifyingEscalator) Escalate(f Finding, d Decision, snoozeHours int) error {
	if e.Inner != nil {
		if err := e.Inner.Escalate(f, d, snoozeHours); err != nil {
			return err
		}
	}
	if e.Outbox != nil {
		title := fmt.Sprintf("triage escalate: %s/%s", f.Kind, f.ID)
		body := fmt.Sprintf("%s (snooze %dh)", d.Reason, snoozeHours)
		if err := e.Outbox.Notify(context.Background(), title, body); err != nil {
			// Best-effort notification: a failed local append must not abort the
			// round — the escalation (snooze + audit) already happened.
			if e.Audit != nil && e.Now != nil {
				_, _ = e.Audit.Append("notify_failed", map[string]any{
					"kind": f.Kind, "id": f.ID, "error": err.Error(),
				}, e.Now())
			}
			return nil
		}
	}
	return nil
}
