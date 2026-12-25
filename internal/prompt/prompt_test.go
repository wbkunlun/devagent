package prompt

import "testing"

func TestRenderOrdersLayers(t *testing.T) {
	spec := Spec{
		Static: []string{"You are devagent.", "Repo: hermes-agent."},
		Ticket: []string{"Ticket: simple-fix", "Test: go test ./..."},
		Role:   []string{"You are the reviewer. Verdict only."},
	}
	p, err := spec.Render()
	if err != nil {
		t.Fatalf("render: %v", err)
	}
	wantLayers := []string{"static", "static", "ticket", "ticket", "role"}
	if len(p.Blocks) != len(wantLayers) {
		t.Fatalf("got %d blocks, want %d", len(p.Blocks), len(wantLayers))
	}
	for i, want := range wantLayers {
		if p.Blocks[i].Layer != want {
			t.Fatalf("block %d layer = %q, want %q", i, p.Blocks[i].Layer, want)
		}
	}
}

func TestRenderIsByteStable(t *testing.T) {
	spec := Spec{
		Static: []string{"system prefix"},
		Ticket: []string{"ticket body"},
		Role:   []string{"role tail"},
	}
	a, err := spec.Render()
	if err != nil {
		t.Fatalf("render a: %v", err)
	}
	b, err := spec.Render()
	if err != nil {
		t.Fatalf("render b: %v", err)
	}
	if a.Text() != b.Text() {
		t.Fatalf("render not byte-stable:\n%q\nvs\n%q", a.Text(), b.Text())
	}
	if len(a.Breakpoints) != len(b.Breakpoints) {
		t.Fatalf("breakpoint plan not stable")
	}
}

func TestBreakpointPlan(t *testing.T) {
	spec := Spec{
		Static: []string{"s1", "s2"},
		Ticket: []string{"t1"},
		Role:   []string{"r1"},
	}
	p, err := spec.Render()
	if err != nil {
		t.Fatalf("render: %v", err)
	}
	// One breakpoint at the end of the static layer, one at the very end.
	want := []int{1, 3}
	if len(p.Breakpoints) != len(want) {
		t.Fatalf("breakpoints = %v, want %v", p.Breakpoints, want)
	}
	for i := range want {
		if p.Breakpoints[i] != want[i] {
			t.Fatalf("breakpoints = %v, want %v", p.Breakpoints, want)
		}
	}
	if len(p.Breakpoints) > MaxBreakpoints {
		t.Fatalf("breakpoints exceed provider limit")
	}
}

func TestBreakpointsDedupedWhenOnlyStatic(t *testing.T) {
	spec := Spec{Static: []string{"s1"}}
	p, err := spec.Render()
	if err != nil {
		t.Fatalf("render: %v", err)
	}
	if len(p.Breakpoints) != 1 || p.Breakpoints[0] != 0 {
		t.Fatalf("breakpoints = %v, want [0]", p.Breakpoints)
	}
}

func TestValidateRejectsEmptyStatic(t *testing.T) {
	for _, static := range [][]string{nil, {""}, {" ", "\t"}} {
		spec := Spec{Static: static, Role: []string{"role tail"}}
		if _, err := spec.Render(); err == nil {
			t.Fatalf("want error for empty static layer %v, got nil", static)
		}
	}
}

func TestValidateRejectsVolatileStatic(t *testing.T) {
	for _, bad := range []string{
		"Generated at 2026-12-24T10:00:00Z by runner",
		"request id 550e8400-e29b-41d4-a716-446655440000",
	} {
		spec := Spec{Static: []string{bad}, Role: []string{"role tail"}}
		if _, err := spec.Render(); err == nil {
			t.Fatalf("want volatile content rejected in static layer: %q", bad)
		}
	}
}

func TestTicketLayerMayCarryTicketLocalDates(t *testing.T) {
	// Per-ticket content is byte-stable for the life of the ticket, so a
	// ticket-local date is cacheable and must be allowed.
	spec := Spec{Static: []string{"system"}, Ticket: []string{"Created: 2026-12-24"}, Role: []string{"role"}}
	if _, err := spec.Render(); err != nil {
		t.Fatalf("ticket-local date must be allowed: %v", err)
	}
}

func TestLayerText(t *testing.T) {
	spec := Spec{
		Static: []string{"a", "b"},
		Ticket: []string{"t"},
		Role:   []string{"r"},
	}
	p, err := spec.Render()
	if err != nil {
		t.Fatalf("render: %v", err)
	}
	if got, want := p.Layer(LayerStatic), "a\nb"; got != want {
		t.Fatalf("static layer = %q, want %q", got, want)
	}
	if got := p.Layer(LayerRole); got != "r" {
		t.Fatalf("role layer = %q", got)
	}
}
