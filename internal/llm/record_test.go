package llm

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type stubClient struct {
	resp  Response
	err   error
	calls int
	last  Request
}

func (s *stubClient) Complete(_ context.Context, req Request) (Response, error) {
	s.calls++
	s.last = req
	if s.err != nil {
		return Response{}, s.err
	}
	return s.resp, nil
}

func TestRecordReplayRoundTrip(t *testing.T) {
	dir := t.TempDir()
	req := Request{Model: "m", System: "s", Messages: []Message{{Role: "user", Text: "hi"}}}
	want := Response{Text: "hello", StopReason: "end_turn", Usage: Usage{Input: 10, CacheCreation: 5, Output: 2}}

	rec := RecordClient{Next: &stubClient{resp: want}, Dir: dir}
	got, err := rec.Complete(context.Background(), req)
	if err != nil {
		t.Fatalf("record: %v", err)
	}
	if got.Text != want.Text {
		t.Fatalf("record changed the response: %+v", got)
	}

	path := filepath.Join(dir, req.Hash()+".json")
	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("fixture missing: %v", err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("fixture perm = %v, want 0600", info.Mode().Perm())
	}

	back, err := ReplayClient{Dir: dir}.Complete(context.Background(), req)
	if err != nil {
		t.Fatalf("replay: %v", err)
	}
	if back != want {
		t.Fatalf("replay mismatch:\n%+v\nvs\n%+v", back, want)
	}
}

func TestReplayMissIsDeterministicError(t *testing.T) {
	dir := t.TempDir()
	rep := ReplayClient{Dir: dir}
	_, err := rep.Complete(context.Background(), Request{Model: "m", System: "other"})
	if err == nil || !strings.Contains(err.Error(), "no fixture") {
		t.Fatalf("want deterministic no-fixture error, got %v", err)
	}
}

func TestReplayReturnsRecordedFailure(t *testing.T) {
	dir := t.TempDir()
	req := Request{Model: "m", System: "s", Messages: []Message{{Role: "user", Text: "x"}}}
	rec := RecordClient{Next: &stubClient{err: errors.New("boom")}, Dir: dir}
	if _, err := rec.Complete(context.Background(), req); err == nil {
		t.Fatal("want passthrough error from record")
	}
	_, err := ReplayClient{Dir: dir}.Complete(context.Background(), req)
	if err == nil || err.Error() != "boom" {
		t.Fatalf("replay must return the recorded error, got %v", err)
	}
}

func TestRecordSurfacesWriteFailure(t *testing.T) {
	// Dir points at a regular file, so the fixture write must fail loudly
	// instead of silently dropping the recording.
	file := filepath.Join(t.TempDir(), "blocker")
	if err := os.WriteFile(file, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	rec := RecordClient{Next: &stubClient{resp: Response{Text: "ok"}}, Dir: file}
	_, err := rec.Complete(context.Background(), Request{Model: "m", System: "s"})
	if err == nil {
		t.Fatal("want fixture write failure to surface")
	}
}
