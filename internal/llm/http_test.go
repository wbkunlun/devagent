package llm

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestHTTPClientComplete(t *testing.T) {
	var gotPath, gotKey, gotVer, gotCT string
	var gotBody map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		gotKey = r.Header.Get("x-api-key")
		gotVer = r.Header.Get("anthropic-version")
		gotCT = r.Header.Get("content-type")
		_ = json.NewDecoder(r.Body).Decode(&gotBody)
		w.Header().Set("content-type", "application/json")
		_, _ = w.Write([]byte(`{"content":[{"type":"text","text":"hi "},{"type":"text","text":"there"}],"stop_reason":"end_turn","usage":{"input_tokens":10,"cache_creation_input_tokens":3,"cache_read_input_tokens":7,"output_tokens":4}}`))
	}))
	defer srv.Close()
	c := &HTTPClient{BaseURL: srv.URL, APIKey: "k", MaxTokens: 256}
	resp, err := c.Complete(context.Background(), Request{
		Model: "m", System: "S",
		Messages: []Message{{Role: "user", Text: "U"}, {Role: "system", Text: "ROLE"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if gotPath != "/v1/messages" || gotKey != "k" {
		t.Errorf("path=%q key=%q", gotPath, gotKey)
	}
	if gotVer != "2023-06-01" || gotCT != "application/json" {
		t.Errorf("anthropic-version=%q content-type=%q", gotVer, gotCT)
	}
	if gotBody["model"] != "m" || gotBody["system"] != "S" || gotBody["max_tokens"].(float64) != 256 {
		t.Errorf("body=%v", gotBody)
	}
	msgs, ok := gotBody["messages"].([]any)
	if !ok || len(msgs) != 2 {
		t.Errorf("messages=%v", gotBody["messages"])
	} else {
		m0, _ := msgs[0].(map[string]any)
		m1, _ := msgs[1].(map[string]any)
		if m0["role"] != "user" || m0["content"] != "U" || m1["role"] != "system" || m1["content"] != "ROLE" {
			t.Errorf("msgs[0]=%v msgs[1]=%v", m0, m1)
		}
	}
	if resp.Text != "hi there" || resp.StopReason != "end_turn" {
		t.Errorf("resp=%+v", resp)
	}
	if resp.Usage.Input != 10 || resp.Usage.CacheCreation != 3 || resp.Usage.CacheRead != 7 || resp.Usage.Output != 4 {
		t.Errorf("usage=%+v", resp.Usage)
	}
}

func TestHTTPClientErrors(t *testing.T) {
	if _, err := (&HTTPClient{}).Complete(context.Background(), Request{Model: "m"}); err == nil {
		t.Error("empty base URL must error")
	}
	rate := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "slow down", http.StatusTooManyRequests)
	}))
	defer rate.Close()
	if _, err := (&HTTPClient{BaseURL: rate.URL}).Complete(context.Background(), Request{Model: "m"}); err == nil || !strings.Contains(err.Error(), "429") {
		t.Errorf("non-2xx err = %v", err)
	}
	bad := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write([]byte("not json")) }))
	defer bad.Close()
	if _, err := (&HTTPClient{BaseURL: bad.URL}).Complete(context.Background(), Request{Model: "m"}); err == nil {
		t.Error("invalid JSON must error")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := (&HTTPClient{BaseURL: rate.URL}).Complete(ctx, Request{Model: "m"}); err == nil {
		t.Error("canceled ctx must error")
	}
}

func TestHTTPClientResponseCap(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, strings.Repeat("x", 4<<20+16))
	}))
	defer srv.Close()
	_, err := (&HTTPClient{BaseURL: srv.URL}).Complete(context.Background(), Request{Model: "m"})
	if err == nil || !strings.Contains(err.Error(), "4MiB cap") {
		t.Errorf("over-cap err = %v", err)
	}
}
