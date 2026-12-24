package llm

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
)

// fixtureFile is the on-disk shape of one recorded model call.
type fixtureFile struct {
	Hash     string   `json:"hash"`
	Request  Request  `json:"request"`
	Response Response `json:"response"`
	Error    string   `json:"error,omitempty"`
}

// RecordClient wraps a real client and writes one fixture file per unique
// request, keyed by the request hash. Recorded fixtures are the regression
// asset for make replay: the same input must always replay the same response,
// so a cache-strategy regression shows up as a fixture mismatch instead of a
// silent behavior change.
type RecordClient struct {
	Next Client
	Dir  string
}

// Complete calls Next, then persists the fixture. The original response and
// error are returned; a fixture-write failure surfaces (a lost recording is a
// lost regression asset, not a detail).
func (c RecordClient) Complete(ctx context.Context, req Request) (Response, error) {
	resp, err := c.Next.Complete(ctx, req)
	f := fixtureFile{Hash: req.Hash(), Request: req, Response: resp}
	if err != nil {
		f.Error = err.Error()
	}
	if cerr := c.write(f); cerr != nil {
		return resp, errors.Join(err, fmt.Errorf("llm: record fixture: %w", cerr))
	}
	return resp, err
}

func (c RecordClient) write(f fixtureFile) error {
	if err := os.MkdirAll(c.Dir, 0o700); err != nil {
		return err
	}
	b, err := json.MarshalIndent(&f, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(c.Dir, f.Hash+".json"), b, 0o600)
}

// ReplayClient answers model calls from recorded fixtures. It never touches
// the network: a request without a fixture (or recorded as a failure) fails
// deterministically.
type ReplayClient struct {
	Dir string
}

// Complete replays the fixture for req.
func (c ReplayClient) Complete(_ context.Context, req Request) (Response, error) {
	b, err := os.ReadFile(filepath.Join(c.Dir, req.Hash()+".json"))
	if err != nil {
		if os.IsNotExist(err) {
			return Response{}, fmt.Errorf("llm: no fixture for request %s (record first)", req.Hash())
		}
		return Response{}, fmt.Errorf("llm: read fixture: %w", err)
	}
	var f fixtureFile
	if err := json.Unmarshal(b, &f); err != nil {
		return Response{}, fmt.Errorf("llm: parse fixture: %w", err)
	}
	if f.Error != "" {
		return Response{}, errors.New(f.Error)
	}
	return f.Response, nil
}
