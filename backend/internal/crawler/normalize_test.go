package crawler

import "testing"

func TestChineseNumberToInt(t *testing.T) {
	cases := []struct {
		in     string
		want   int
		wantOK bool
	}{
		{"10", 10, true},
		{"1", 1, true},
		{"一", 1, true},
		{"两", 2, true},
		{"十二", 12, true},
		{"0", 0, false},
		{"abc", 0, false},
		{"", 0, false},
	}
	for _, c := range cases {
		got, ok := chineseNumberToInt(c.in)
		if got != c.want || ok != c.wantOK {
			t.Errorf("chineseNumberToInt(%q) = (%d,%v), want (%d,%v)", c.in, got, ok, c.want, c.wantOK)
		}
	}
}

func TestNormalizeSeasonTitle(t *testing.T) {
	cases := map[string]string{
		"第二季":      "第2季",
		"第二部":      "第2季",
		"第2季":      "第2季",
		"Season 2": "第2季",
		"S02":      "第2季",
	}
	for in, want := range cases {
		if got := normalizeSeasonTitle(in); got != want {
			t.Errorf("normalizeSeasonTitle(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestCleanHTML(t *testing.T) {
	cases := map[string]string{
		"":                          "",
		"<span>x</span>":            "x",
		"a &amp; b":                 "a & b",
		"<p>Hello</p><p>World</p>":  "Hello\n\nWorld",
		"  <div>One</div><br>Two  ": "One\n\nTwo",
	}
	for in, want := range cases {
		if got := cleanHTML(in); got != want {
			t.Errorf("cleanHTML(%q) = %q, want %q", in, got, want)
		}
	}
}
