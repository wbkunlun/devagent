package llm

import "testing"

func TestHashIndependentOfToolOrder(t *testing.T) {
	a := Request{
		Model:  "claude-opus-5-6",
		System: "system prefix",
		Tools: []Tool{
			{Name: "read", Schema: "{}"},
			{Name: "edit", Schema: "{}"},
		},
		Messages: []Message{{Role: "user", Text: "hello"}},
	}
	b := a
	b.Tools = []Tool{
		{Name: "edit", Schema: "{}"},
		{Name: "read", Schema: "{}"},
	}
	ha, err := a.Canonical()
	if err != nil {
		t.Fatalf("canonical a: %v", err)
	}
	hb, err := b.Canonical()
	if err != nil {
		t.Fatalf("canonical b: %v", err)
	}
	if ha != hb {
		t.Fatalf("canonical bytes must not depend on tool order:\n%s\nvs\n%s", ha, hb)
	}
	if a.Hash() != b.Hash() {
		t.Fatal("hash must not depend on tool order")
	}
}

func TestHashChangesWithContent(t *testing.T) {
	a := Request{Model: "m", System: "a", Messages: []Message{{Role: "user", Text: "x"}}}
	b := Request{Model: "m", System: "b", Messages: []Message{{Role: "user", Text: "x"}}}
	if a.Hash() == b.Hash() {
		t.Fatal("different content must hash differently")
	}
	c := Request{Model: "m", System: "a", Messages: []Message{{Role: "user", Text: "x"}, {Role: "system", Text: "tail"}}}
	if a.Hash() == c.Hash() {
		t.Fatal("extra message must change the hash")
	}
}

func TestHashIsSha256Hex(t *testing.T) {
	req := Request{Model: "m", System: "s"}
	h := req.Hash()
	if len(h) != 64 {
		t.Fatalf("hash length = %d, want 64 hex chars", len(h))
	}
}

func TestUsagePromptTokens(t *testing.T) {
	u := Usage{Input: 10, CacheCreation: 20, CacheRead: 70, Output: 5}
	if got := u.PromptTokens(); got != 100 {
		t.Fatalf("prompt tokens = %d, want 100", got)
	}
}
