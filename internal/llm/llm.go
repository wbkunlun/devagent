// Package llm is the model-call seam: a narrow Client interface plus
// canonical request hashing, so model I/O can be recorded and replayed
// byte-deterministically (make replay) and metered into the audit chain.
//
// The seam carries no provider SDK on purpose: the first consumer (review)
// runs behind record/replay fixtures, and a live provider client is a later,
// credential-gated increment. Canonical bytes are the shared contract: equal
// canonical requests share cache prefixes and replay fixtures.
package llm

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"sort"
)

// Tool is one model tool definition. Schema is a JSON-schema string.
type Tool struct {
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	Schema      string `json:"schema"`
}

// Message is one conversation turn. Roles follow the provider convention
// ("user", "assistant"); "system" marks a mid-conversation role tail.
type Message struct {
	Role string `json:"role"`
	Text string `json:"text"`
}

// Request is a complete model call. Every field feeds the cache prefix, so a
// Request must be constructed from byte-stable layers only (see prompt pkg).
type Request struct {
	Model    string    `json:"model"`
	System   string    `json:"system"`
	Tools    []Tool    `json:"tools,omitempty"`
	Messages []Message `json:"messages"`
}

// Usage is the token metering of one call. Input is the uncached prompt
// remainder; cache reads are billed at a fraction of the input price.
type Usage struct {
	Input         int `json:"input"`
	CacheCreation int `json:"cache_creation"`
	CacheRead     int `json:"cache_read"`
	Output        int `json:"output"`
}

// PromptTokens is the total prompt size (the usage identity: input +
// cache_creation + cache_read = whole rendered prompt).
func (u Usage) PromptTokens() int {
	return u.Input + u.CacheCreation + u.CacheRead
}

// Response is one completion.
type Response struct {
	Text       string `json:"text"`
	StopReason string `json:"stop_reason,omitempty"`
	Usage      Usage  `json:"usage"`
}

// Client is the model-call seam. Implementations must be safe for the
// record/replay convention: the same request always yields the same response.
// ctx carries the caller's timeout budget (e.g. the runner's ticket context).
type Client interface {
	Complete(ctx context.Context, req Request) (Response, error)
}

// Canonical renders the request as deterministic JSON with tools sorted by
// name. Equal canonical bytes share cache prefixes and replay fixtures, so
// callers must build requests from byte-stable layers only.
func (r Request) Canonical() (string, error) {
	c := r
	if len(r.Tools) > 1 {
		c.Tools = make([]Tool, len(r.Tools))
		copy(c.Tools, r.Tools)
		sort.Slice(c.Tools, func(i, j int) bool { return c.Tools[i].Name < c.Tools[j].Name })
	}
	b, err := json.Marshal(&c)
	if err != nil {
		return "", err
	}
	return string(b), nil
}

// Hash is the sha256 hex of the canonical request. Marshal of these
// string-only structs cannot fail; a marshal failure yields "" and Canonical
// reports the error.
func (r Request) Hash() string {
	c, err := r.Canonical()
	if err != nil {
		return ""
	}
	sum := sha256.Sum256([]byte(c))
	return hex.EncodeToString(sum[:])
}
