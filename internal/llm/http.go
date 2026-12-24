package llm

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
)

// HTTPClient is an Anthropic-compatible Messages API client behind the
// llm.Client seam. BaseURL is the API root without /v1 (e.g.
// http://127.0.0.1:3425). Credentials are caller-injected and never logged.
type HTTPClient struct {
	BaseURL   string
	APIKey    string
	MaxTokens int
	HTTP      *http.Client
}

type httpMessage struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

type httpTool struct {
	Name        string          `json:"name"`
	Description string          `json:"description,omitempty"`
	InputSchema json.RawMessage `json:"input_schema,omitempty"`
}

type httpRequest struct {
	Model     string        `json:"model"`
	MaxTokens int           `json:"max_tokens"`
	System    string        `json:"system,omitempty"`
	Tools     []httpTool    `json:"tools,omitempty"`
	Messages  []httpMessage `json:"messages"`
}

type httpResponse struct {
	Content []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	} `json:"content"`
	StopReason string `json:"stop_reason"`
	Usage      struct {
		InputTokens              int `json:"input_tokens"`
		CacheCreationInputTokens int `json:"cache_creation_input_tokens"`
		CacheReadInputTokens     int `json:"cache_read_input_tokens"`
		OutputTokens             int `json:"output_tokens"`
	} `json:"usage"`
}

// Complete sends one Messages API request and maps the response onto the
// canonical llm.Response (text blocks joined; usage mapped 1:1).
func (c *HTTPClient) Complete(ctx context.Context, req Request) (Response, error) {
	if strings.TrimSpace(c.BaseURL) == "" {
		return Response{}, errors.New("llm: http client requires a base URL")
	}
	body := httpRequest{Model: req.Model, MaxTokens: c.MaxTokens, System: req.System}
	if body.MaxTokens == 0 {
		body.MaxTokens = 1024
	}
	for _, m := range req.Messages {
		body.Messages = append(body.Messages, httpMessage{Role: m.Role, Content: m.Text})
	}
	for _, tool := range req.Tools {
		t := httpTool{Name: tool.Name, Description: tool.Description}
		if tool.Schema != "" {
			t.InputSchema = json.RawMessage(tool.Schema)
		}
		body.Tools = append(body.Tools, t)
	}
	b, err := json.Marshal(body)
	if err != nil {
		return Response{}, fmt.Errorf("llm: encode request: %w", err)
	}
	url := strings.TrimRight(c.BaseURL, "/") + "/v1/messages"
	hr, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(b))
	if err != nil {
		return Response{}, err
	}
	hr.Header.Set("content-type", "application/json")
	hr.Header.Set("anthropic-version", "2023-06-01")
	if c.APIKey != "" {
		hr.Header.Set("x-api-key", c.APIKey)
	}
	hc := c.HTTP
	if hc == nil {
		hc = http.DefaultClient
	}
	resp, err := hc.Do(hr)
	if err != nil {
		return Response{}, fmt.Errorf("llm: http: %w", err)
	}
	defer resp.Body.Close()
	rb, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if resp.StatusCode/100 != 2 {
		return Response{}, fmt.Errorf("llm: status %d: %s", resp.StatusCode, strings.TrimSpace(string(rb)))
	}
	var out httpResponse
	if err := json.Unmarshal(rb, &out); err != nil {
		return Response{}, fmt.Errorf("llm: decode response: %w", err)
	}
	var text strings.Builder
	for _, blk := range out.Content {
		if blk.Type == "text" {
			text.WriteString(blk.Text)
		}
	}
	return Response{
		Text:       text.String(),
		StopReason: out.StopReason,
		Usage: Usage{
			Input:         out.Usage.InputTokens,
			CacheCreation: out.Usage.CacheCreationInputTokens,
			CacheRead:     out.Usage.CacheReadInputTokens,
			Output:        out.Usage.OutputTokens,
		},
	}, nil
}
