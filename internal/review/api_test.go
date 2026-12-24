package review

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/wbkunlun/devagent/internal/llm"
	"github.com/wbkunlun/devagent/internal/ticket"
)

type fakeClient struct {
	resp  llm.Response
	err   error
	calls int
	last  llm.Request
}

func (f *fakeClient) Complete(_ context.Context, req llm.Request) (llm.Response, error) {
	f.calls++
	f.last = req
	if f.err != nil {
		return llm.Response{}, f.err
	}
	return f.resp, nil
}

func validVerdictJSON() string {
	return `{"verdict":"approve","findings":[{"severity":"minor","loc":"a.go:12","issue":"naming"}]}`
}

func testTicket() *ticket.Ticket {
	return &ticket.Ticket{
		Slug:       "simple-fix",
		Title:      "修复 x",
		Repo:       "/repo",
		DPMS:       "571600",
		TestCmd:    "go test ./...",
		Scope:      []string{"internal/x"},
		Acceptance: []string{"- [x] tests pass"},
		NotDo:      []string{"no refactor"},
	}
}

func TestApiReviewerParsesVerdict(t *testing.T) {
	fc := &fakeClient{resp: llm.Response{Text: validVerdictJSON(), StopReason: "end_turn"}}
	r := &ApiReviewer{Client: fc, Model: "claude-opus-5-6", System: "static prefix"}
	res, err := r.Review(context.Background(), ReviewInput{
		Ticket: testTicket(), Diff: "diff --git a", ChangedFiles: []string{"a.go"},
	})
	if err != nil {
		t.Fatalf("review: %v", err)
	}
	if res.Verdict != VerdictApprove {
		t.Fatalf("verdict = %q, want approve", res.Verdict)
	}
	if len(res.Findings) != 1 || res.Findings[0].Loc != "a.go:12" {
		t.Fatalf("findings = %+v", res.Findings)
	}
	if res.Reviewer != "api:claude-opus-5-6" {
		t.Fatalf("reviewer = %q", res.Reviewer)
	}
}

func TestApiReviewerBuildsLayeredRequest(t *testing.T) {
	fc := &fakeClient{resp: llm.Response{Text: validVerdictJSON()}}
	r := &ApiReviewer{Client: fc, Model: "m", System: "static prefix"}
	in := ReviewInput{Ticket: testTicket(), Diff: "diff --git a", ChangedFiles: []string{"a.go"}}
	if _, err := r.Review(context.Background(), in); err != nil {
		t.Fatalf("review: %v", err)
	}
	req := fc.last
	if req.Model != "m" {
		t.Fatalf("model = %q", req.Model)
	}
	if req.System != "static prefix" {
		t.Fatalf("system must carry the static layer, got %q", req.System)
	}
	if len(req.Messages) != 2 {
		t.Fatalf("messages = %d, want user turn + role tail", len(req.Messages))
	}
	user := req.Messages[0]
	if user.Role != "user" {
		t.Fatalf("first message role = %q, want user", user.Role)
	}
	if !strings.Contains(user.Text, "simple-fix") {
		t.Fatal("user turn must carry the ticket layer")
	}
	if !strings.Contains(user.Text, "diff --git a") {
		t.Fatal("user turn must carry the diff")
	}
	tail := req.Messages[1]
	if tail.Role != "system" {
		t.Fatalf("role tail role = %q, want system (mid-conversation channel)", tail.Role)
	}
	if !strings.Contains(tail.Text, "reviewer") {
		t.Fatalf("role tail text = %q", tail.Text)
	}

	// Byte stability: the same review input must hash to the same request —
	// this is what makes the request cacheable and replayable.
	h1 := req.Hash()
	if _, err := r.Review(context.Background(), in); err != nil {
		t.Fatalf("second review: %v", err)
	}
	if fc.last.Hash() != h1 {
		t.Fatal("same input must render byte-identical requests")
	}
}

func TestApiReviewerRoleOverride(t *testing.T) {
	fc := &fakeClient{resp: llm.Response{Text: validVerdictJSON()}}
	r := &ApiReviewer{Client: fc, Model: "m", System: "s", Role: "custom tail"}
	if _, err := r.Review(context.Background(), ReviewInput{Ticket: testTicket()}); err != nil {
		t.Fatalf("review: %v", err)
	}
	if fc.last.Messages[1].Text != "custom tail" {
		t.Fatalf("role override not applied: %q", fc.last.Messages[1].Text)
	}
}

func TestApiReviewerRejectsInvalidVerdict(t *testing.T) {
	fc := &fakeClient{resp: llm.Response{Text: `{"verdict":"banana"}`}}
	r := &ApiReviewer{Client: fc, Model: "m", System: "s"}
	_, err := r.Review(context.Background(), ReviewInput{Ticket: testTicket()})
	if err == nil || !strings.Contains(err.Error(), "verdict") {
		t.Fatalf("want invalid-verdict error, got %v", err)
	}
}

func TestApiReviewerRejectsBadLoc(t *testing.T) {
	fc := &fakeClient{resp: llm.Response{Text: `{"verdict":"approve","findings":[{"severity":"minor","loc":"a.go","issue":"x"}]}`}}
	r := &ApiReviewer{Client: fc, Model: "m", System: "s"}
	_, err := r.Review(context.Background(), ReviewInput{Ticket: testTicket()})
	if err == nil || !strings.Contains(err.Error(), "file:line") {
		t.Fatalf("want file:line shaped loc error, got %v", err)
	}
}

func TestApiReviewerRejectsNonJSON(t *testing.T) {
	fc := &fakeClient{resp: llm.Response{Text: "not json at all"}}
	r := &ApiReviewer{Client: fc, Model: "m", System: "s"}
	_, err := r.Review(context.Background(), ReviewInput{Ticket: testTicket()})
	if err == nil || !strings.Contains(err.Error(), "JSON") {
		t.Fatalf("want JSON error, got %v", err)
	}
}

func TestApiReviewerRequiresSetup(t *testing.T) {
	in := ReviewInput{Ticket: testTicket()}
	if _, err := (&ApiReviewer{Model: "m", System: "s"}).Review(context.Background(), in); err == nil {
		t.Fatal("want error for nil client")
	}
	fc := &fakeClient{resp: llm.Response{Text: validVerdictJSON()}}
	if _, err := (&ApiReviewer{Client: fc, System: "s"}).Review(context.Background(), in); err == nil {
		t.Fatal("want error for empty model")
	}
	if _, err := (&ApiReviewer{Client: fc, Model: "m"}).Review(context.Background(), in); err == nil {
		t.Fatal("want error for empty system (static layer)")
	}
	if _, err := (&ApiReviewer{Client: fc, Model: "m", System: "s"}).Review(context.Background(), ReviewInput{}); err == nil {
		t.Fatal("want error for nil ticket")
	}
	if fc.calls != 0 {
		t.Fatalf("client must not be called when setup invalid, calls = %d", fc.calls)
	}
}

func TestApiReviewerSurfacesClientError(t *testing.T) {
	fc := &fakeClient{err: errors.New("boom")}
	r := &ApiReviewer{Client: fc, Model: "m", System: "s"}
	_, err := r.Review(context.Background(), ReviewInput{Ticket: testTicket()})
	if err == nil || !strings.Contains(err.Error(), "model call") {
		t.Fatalf("want wrapped model-call error, got %v", err)
	}
}
