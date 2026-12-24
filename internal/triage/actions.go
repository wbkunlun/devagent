package triage

import (
	"context"
	"fmt"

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
	byID := make(map[string]Finding, len(findings))
	for _, f := range findings {
		byID[f.ID] = f
	}
	var out []Applied
	for _, d := range decs {
		f := byID[d.FindingID]
		res := "ok"
		switch d.Op {
		case "requeue":
			if deps.Queue != nil {
				if err := deps.Queue.RequeueFailed(f.ID); err != nil {
					res = "noop: " + err.Error()
				}
			}
		case "archive":
			if deps.Queue != nil {
				if err := deps.Queue.ArchiveFailed(f.ID); err != nil {
					res = "noop: " + err.Error()
				}
			}
		case "ack", "reject":
			if deps.Store != nil {
				deps.Store.MarkSeen(f.ID)
				_ = deps.Store.Save()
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
// outbox (the human-facing sink).
type NotifyingEscalator struct {
	Inner  Escalator
	Outbox *notify.Outbox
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
		return e.Outbox.Notify(context.Background(), title, body)
	}
	return nil
}
