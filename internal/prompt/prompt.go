// Package prompt renders model prompts in byte-stable layers so that prompt
// caching actually works: a cache key is the exact bytes of the rendered
// prefix, so every byte that varies between calls must live in the role tail,
// never in the static or ticket layers.
//
// Layers, in render order:
//
//	static — system/repo context; byte-frozen across tickets (shared prefix)
//	ticket — per-ticket content; byte-stable for the life of one ticket
//	role   — role instructions and volatile state; the only tail layer
//
// Render is a pure function of the spec: the same spec always renders
// byte-identical output, which is also what keeps make replay deterministic.
package prompt

import (
	"errors"
	"fmt"
	"regexp"
	"strings"
)

// Layer names, in render order.
const (
	LayerStatic = "static"
	LayerTicket = "ticket"
	LayerRole   = "role"
)

// MaxBreakpoints mirrors the provider limit of cache_control markers per
// request (4). The planned breakpoints never exceed it.
const MaxBreakpoints = 4

// Block is one rendered chunk with its layer.
type Block struct {
	Layer string
	Text  string
}

// Prompt is the rendered plan: blocks in layer order plus cache breakpoint
// positions (indices into Blocks).
type Prompt struct {
	Blocks      []Block
	Breakpoints []int
}

// Text joins all blocks with blank lines.
func (p Prompt) Text() string {
	parts := make([]string, len(p.Blocks))
	for i, b := range p.Blocks {
		parts[i] = b.Text
	}
	return strings.Join(parts, "\n\n")
}

// Layer returns the blocks of one layer joined with newlines.
func (p Prompt) Layer(layer string) string {
	var parts []string
	for _, b := range p.Blocks {
		if b.Layer == layer {
			parts = append(parts, b.Text)
		}
	}
	return strings.Join(parts, "\n")
}

// Spec is the layered prompt plan.
type Spec struct {
	Static []string
	Ticket []string
	Role   []string
}

// volatileRe matches per-call volatile content: ISO-8601-ish timestamps and
// UUIDs. Either in a cacheable layer silently invalidates the prefix for
// every later call.
var volatileRe = regexp.MustCompile(
	`\d{4}-\d{2}-\d{2}T\d{2}:\d{2}` +
		`|[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}`)

// validate enforces the caching invariants: at least one static block, and no
// volatile content in the static layer. The ticket layer is exempt (byte-
// stable for the life of the ticket) and the role layer is the volatile tail
// by design.
func (s Spec) validate() error {
	hasStatic := false
	for _, t := range s.Static {
		if volatileRe.MatchString(t) {
			return fmt.Errorf("prompt: volatile content (timestamp/uuid) in static layer: %.80q", t)
		}
		if strings.TrimSpace(t) != "" {
			hasStatic = true
		}
	}
	if !hasStatic {
		return errors.New("prompt: static layer must not be empty")
	}
	return nil
}

// Render lays the layers out in fixed order (static → ticket → role, empty
// blocks dropped) and plans breakpoints: one at the end of the static layer
// and one at the very end of the prompt (session tail). Same input, same
// bytes, same plan — always.
func (s Spec) Render() (Prompt, error) {
	if err := s.validate(); err != nil {
		return Prompt{}, err
	}
	var blocks []Block
	add := func(layer string, texts []string) {
		for _, t := range texts {
			if strings.TrimSpace(t) != "" {
				blocks = append(blocks, Block{Layer: layer, Text: t})
			}
		}
	}
	add(LayerStatic, s.Static)
	add(LayerTicket, s.Ticket)
	add(LayerRole, s.Role)

	var bps []int
	lastStatic := -1
	for i, b := range blocks {
		if b.Layer == LayerStatic {
			lastStatic = i
		}
	}
	if lastStatic >= 0 {
		bps = append(bps, lastStatic)
	}
	if len(blocks) > 0 {
		if tail := len(blocks) - 1; len(bps) == 0 || bps[len(bps)-1] != tail {
			bps = append(bps, tail)
		}
	}
	if len(bps) > MaxBreakpoints {
		return Prompt{}, fmt.Errorf("prompt: %d breakpoints exceed the provider limit of %d", len(bps), MaxBreakpoints)
	}
	return Prompt{Blocks: blocks, Breakpoints: bps}, nil
}
