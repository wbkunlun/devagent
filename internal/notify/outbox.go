// Package notify holds the minimal human-notification sink for the skeleton:
// an append-only outbox JSONL that a delivery plugin (wecom, mail, …) can
// drain later. It never talks to the network itself.
package notify

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"time"
)

// Message is one outbox line.
type Message struct {
	Ts    string `json:"ts"`
	Title string `json:"title"`
	Body  string `json:"body"`
}

// Outbox appends messages to <Dir>/outbox.jsonl.
type Outbox struct {
	Dir   string
	Clock func() time.Time
}

// Open creates the outbox directory.
func Open(dir string, clk func() time.Time) (*Outbox, error) {
	if dir == "" {
		return nil, errors.New("notify: empty outbox dir")
	}
	if clk == nil {
		return nil, errors.New("notify: nil clock")
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	return &Outbox{Dir: dir, Clock: clk}, nil
}

// Notify appends one message (deterministic timestamp via the injected clock).
func (o *Outbox) Notify(_ context.Context, title, body string) error {
	if o == nil {
		return errors.New("notify: nil outbox")
	}
	rec := Message{Ts: o.Clock().UTC().Format(time.RFC3339), Title: title, Body: body}
	b, err := json.Marshal(rec)
	if err != nil {
		return err
	}
	f, err := os.OpenFile(filepath.Join(o.Dir, "outbox.jsonl"), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return err
	}
	defer f.Close()
	// A single write(2) on an O_APPEND fd is atomic for regular files, so no
	// flock is needed here — unlike state.Audit, whose read-then-write
	// hash-chain update does require locking.
	_, err = f.Write(append(b, '\n'))
	return err
}
