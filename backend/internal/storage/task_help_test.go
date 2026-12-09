package storage

import (
	"strings"
	"testing"
)

func TestParseChineseNumber(t *testing.T) {
	cases := []struct {
		in   string
		want int
	}{
		{"", -1},
		{"十", 10},
		{"二十三", 23},
		{"一百零五", 105},
		{"零", 0},
		{"abc", -1},
	}
	for _, c := range cases {
		if got := parseChineseNumber(c.in); got != c.want {
			t.Errorf("parseChineseNumber(%q) = %d, want %d", c.in, got, c.want)
		}
	}
}

func TestEscapeSQLLike(t *testing.T) {
	cases := []struct{ in, want string }{
		{`50%`, `50\%`},
		{`a_b`, `a\_b`},
		{`x\y`, `x\\y`},
		{`plain`, `plain`},
	}
	for _, c := range cases {
		if got := escapeSQLLike(c.in); got != c.want {
			t.Errorf("escapeSQLLike(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}

func TestSanitizeTaskErrorMsg(t *testing.T) {
	if got := SanitizeTaskErrorMsg(""); got != "" {
		t.Errorf("expected empty, got %q", got)
	}
	if got := SanitizeTaskErrorMsg("  hi  "); got != "hi" {
		t.Errorf("expected trimmed %q, got %q", "hi", got)
	}
	if got := SanitizeTaskErrorMsg("<b>hi</b>"); got != "hi" {
		t.Errorf("expected HTML stripped to %q, got %q", "hi", got)
	}
	long := SanitizeTaskErrorMsg(strings.Repeat("a", 400))
	if len([]rune(long)) != 300 || !strings.HasSuffix(long, "...") {
		t.Errorf("expected 300-rune truncated message ending in '...', got len=%d", len([]rune(long)))
	}
}
