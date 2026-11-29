package api

import (
	"fmt"
	"testing"
)

func TestParseSourceIDs(t *testing.T) {
	if got := parseSourceIDs(""); got != nil {
		t.Fatalf("expected nil for empty input, got %v", got)
	}

	got := parseSourceIDs(" src_a , src_a, ,src_b,")
	if len(got) != 2 || got[0] != "src_a" || got[1] != "src_b" {
		t.Fatalf("expected trimmed deduplicated ids, got %v", got)
	}

	// An unbounded ?sources= list must not turn into an unbounded fan-out.
	raw := ""
	for i := 0; i < maxSearchSources*3; i++ {
		if i > 0 {
			raw += ","
		}
		raw += fmt.Sprintf("src_%d", i)
	}
	if got := parseSourceIDs(raw); len(got) != maxSearchSources {
		t.Fatalf("expected %d ids after capping, got %d", maxSearchSources, len(got))
	}
}
