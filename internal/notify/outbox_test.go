package notify

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestOutboxNotify(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "outbox")
	now := time.Date(2026, 12, 24, 12, 0, 0, 0, time.UTC)
	o, err := Open(dir, func() time.Time { return now })
	if err != nil {
		t.Fatal(err)
	}
	if err := o.Notify(context.Background(), "title-1", "body-1"); err != nil {
		t.Fatal(err)
	}
	if err := o.Notify(context.Background(), "title-2", "body-2"); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(filepath.Join(dir, "outbox.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(string(b)), "\n")
	if len(lines) != 2 || !strings.Contains(lines[0], `"title":"title-1"`) || !strings.Contains(lines[1], `"body":"body-2"`) || !strings.Contains(lines[0], "2026-12-24T12:00:00Z") {
		t.Errorf("outbox = %q", b)
	}
}
