package downloader

import (
	"net/url"
	"reflect"
	"testing"
)

func TestParseHLSAttributes(t *testing.T) {
	tests := []struct {
		name string
		line string
		want map[string]string
	}{
		{
			name: "basic key-value pairs",
			line: `#EXT-X-KEY:METHOD=AES-128,URI="https://cdn.example.com/key.bin"`,
			want: map[string]string{
				"METHOD": "AES-128",
				"URI":    "https://cdn.example.com/key.bin",
			},
		},
		{
			name: "comma inside quoted value is preserved",
			line: `#EXT-X-MAP:URI="https://cdn.example.com/a,b.mp4",BYTERANGE="100@0"`,
			want: map[string]string{
				"URI":       "https://cdn.example.com/a,b.mp4",
				"BYTERANGE": "100@0",
			},
		},
		{
			name: "whitespace around keys and values is trimmed",
			line: `#EXT-X-STREAM-INF: BANDWIDTH = 1280000 , RESOLUTION=" 640x360 "`,
			want: map[string]string{
				"BANDWIDTH":  "1280000",
				"RESOLUTION": " 640x360 ",
			},
		},
		{
			name: "no colon yields empty map",
			line: "justtext",
			want: map[string]string{},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := parseHLSAttributes(tt.line); !reflect.DeepEqual(got, tt.want) {
				t.Errorf("parseHLSAttributes(%q) = %v, want %v", tt.line, got, tt.want)
			}
		})
	}
}

func TestParseMapLine(t *testing.T) {
	base := mustParseURL(t, "https://cdn.example.com/hls/index.m3u8?token=abc")

	got := parseMapLine(`#EXT-X-MAP:URI="init.mp4"`, base)
	if want := "https://cdn.example.com/hls/init.mp4?token=abc"; got != want {
		t.Errorf("parseMapLine relative = %q, want %q", got, want)
	}

	if got := parseMapLine(`#EXT-X-MAP:BYTERANGE="100@0"`, base); got != "" {
		t.Errorf("parseMapLine without URI = %q, want empty", got)
	}
}

func TestParseKeyLineRejectsUnsupportedEncryption(t *testing.T) {
	base := mustParseURL(t, "https://cdn.example.com/hls/index.m3u8")
	for _, line := range []string{
		`#EXT-X-KEY:METHOD=SAMPLE-AES,URI="key.bin"`,
		`#EXT-X-KEY:METHOD=AES-128,KEYFORMAT="com.example.drm",URI="key.bin"`,
		`#EXT-X-KEY:METHOD=AES-128,URI="key.bin",IV=0x1234567890123456789012345678901234`,
		`#EXT-X-KEY:METHOD=AES-128,URI="key.bin",IV=not-hex`,
		`#EXT-X-KEY:METHOD=AES-128,URI="key.bin",IV=0x`,
		`#EXT-X-KEY:METHOD=AES-128`,
	} {
		if _, _, err := parseKeyLine(line, base); err == nil {
			t.Errorf("parseKeyLine(%q) accepted unsupported or invalid encryption", line)
		}
	}
	if key, iv, err := parseKeyLine(`#EXT-X-KEY:METHOD=NONE`, base); err != nil || key != "" || iv != nil {
		t.Fatalf("METHOD=NONE returned key=%q IV=%x err=%v", key, iv, err)
	}
}

func TestPlaylistQueryStaysOnItsOrigin(t *testing.T) {
	base := mustParseURL(t, "https://cdn.example/show/index.m3u8?token=local")
	if got := resolveURL(base, "//audio.example/track"); got != "https://audio.example/track" {
		t.Fatalf("unexpected cross-origin URL %q", got)
	}
}

func TestIsAdSegmentURL(t *testing.T) {
	adURLs := []string{
		"https://ad.example.com/seg1.ts",
		"https://ADS.example.com/seg1.ts",
		"https://adserver.example.com/x.ts",
		"https://cdn.example.com/advert/clip.ts",
		"https://cdn.example.com/ads/clip.ts",
		"https://cdn.example.com/guanggao/clip.ts",
		"https://static.doubleclick.net/clip.ts",
		"https://pagead2.googlesyndication.com/clip.ts",
	}
	for _, u := range adURLs {
		if !isAdSegmentURL(u) {
			t.Errorf("isAdSegmentURL(%q) = false, want true", u)
		}
	}

	cleanURLs := []string{
		"https://cdn.example.com/video/seg1.ts",
		"https://cdn.example.com/load/seg1.ts", // "ad" as substring must not match
		"https://cdn.example.com/header/seg1.ts",
		"https://cdn.example.com/video/index.m3u8",
	}
	for _, u := range cleanURLs {
		if isAdSegmentURL(u) {
			t.Errorf("isAdSegmentURL(%q) = true, want false", u)
		}
	}
}

func TestDetectVideoExtension(t *testing.T) {
	tests := []struct {
		rawURL string
		want   string
	}{
		{"https://example.com/a.mkv", ".mkv"},
		{"https://example.com/a.webm?x=1", ".webm"},
		{"https://example.com/a.MOV", ".mov"},
		{"https://example.com/a.flv", ".flv"},
		{"https://example.com/a.avi", ".avi"},
		{"https://example.com/a.m4v", ".m4v"},
		{"https://example.com/a.mp4", ".mp4"},
		{"https://example.com/live/index.m3u8", ".mp4"},
		{"https://example.com/no-extension", ".mp4"},
		{"://invalid", ".mp4"},
	}

	for _, tt := range tests {
		if got := detectVideoExtension(tt.rawURL); got != tt.want {
			t.Errorf("detectVideoExtension(%q) = %q, want %q", tt.rawURL, got, tt.want)
		}
	}
}

func TestSortSegmentsNatural(t *testing.T) {
	files := []string{
		"/tmp/10.ts",
		"/tmp/2.ts",
		"/tmp/100000.ts",
		"/tmp/99999.ts",
		"/tmp/1.ts",
	}
	sortSegmentsNatural(files)

	want := []string{
		"/tmp/1.ts",
		"/tmp/2.ts",
		"/tmp/10.ts",
		"/tmp/99999.ts",
		"/tmp/100000.ts",
	}
	if !reflect.DeepEqual(files, want) {
		t.Errorf("sortSegmentsNatural = %v, want %v", files, want)
	}
}

func TestSortSegmentsNaturalNonNumericFallback(t *testing.T) {
	files := []string{"/tmp/b.ts", "/tmp/a.ts"}
	sortSegmentsNatural(files)
	want := []string{"/tmp/a.ts", "/tmp/b.ts"}
	if !reflect.DeepEqual(files, want) {
		t.Errorf("sortSegmentsNatural non-numeric = %v, want %v", files, want)
	}
}

func mustParseURL(t *testing.T, raw string) *url.URL {
	t.Helper()
	u, err := url.Parse(raw)
	if err != nil {
		t.Fatalf("url.Parse(%q) failed: %v", raw, err)
	}
	return u
}
