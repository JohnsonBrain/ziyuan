package crawler

import (
	"testing"
)

func TestParsePlaylists_HTMLEntities(t *testing.T) {
	playFrom := "kbm3u8"
	playURL := "第01集 &amp; 预告$https://cdn.example.com/play.m3u8?token=abc&amp;expires=1700000000#第02集$https://cdn.example.com/play2.m3u8?k=1&amp;v=2"

	playlists := ParsePlaylists(playFrom, playURL)
	if len(playlists) != 1 {
		t.Fatalf("expected 1 playlist, got %d", len(playlists))
	}

	eps := playlists[0].Episodes
	if len(eps) != 2 {
		t.Fatalf("expected 2 episodes, got %d", len(eps))
	}

	expectedEp1Name := "第01集 & 预告"
	expectedEp1URL := "https://cdn.example.com/play.m3u8?token=abc&expires=1700000000"
	if eps[0].Name != expectedEp1Name {
		t.Errorf("expected ep1 name %q, got %q", expectedEp1Name, eps[0].Name)
	}
	if eps[0].URL != expectedEp1URL {
		t.Errorf("expected ep1 url %q, got %q", expectedEp1URL, eps[0].URL)
	}

	expectedEp2URL := "https://cdn.example.com/play2.m3u8?k=1&v=2"
	if eps[1].URL != expectedEp2URL {
		t.Errorf("expected ep2 url %q, got %q", expectedEp2URL, eps[1].URL)
	}
}

func TestParsePlaylists_SmartRanking(t *testing.T) {
	// 3 lines: line 0 is iframe with 1 episode; line 1 is m3u8 with 3 episodes; line 2 is mp4 with 2 episodes
	playFrom := "iframe$$$kbm3u8$$$mp4"
	playURL := "预告$https://example.com/player.php?id=123$$$第01集$https://cdn.com/01.m3u8#第02集$https://cdn.com/02.m3u8#第03集$https://cdn.com/03.m3u8$$$第01集$https://cdn.com/01.mp4#第02集$https://cdn.com/02.mp4"

	playlists := ParsePlaylists(playFrom, playURL)
	if len(playlists) != 3 {
		t.Fatalf("expected 3 playlists, got %d", len(playlists))
	}

	// First should be kbm3u8 (direct m3u8 stream + 3 episodes)
	if playlists[0].From != "kbm3u8" {
		t.Errorf("expected first playlist to be 'kbm3u8', got '%s'", playlists[0].From)
	}

	// Second should be mp4 (direct mp4 stream)
	if playlists[1].From != "mp4" {
		t.Errorf("expected second playlist to be 'mp4', got '%s'", playlists[1].From)
	}

	// Third should be iframe (web parse)
	if playlists[2].From != "iframe" {
		t.Errorf("expected third playlist to be 'iframe', got '%s'", playlists[2].From)
	}
}

func TestParsePlaylists_NewlineDelimiters(t *testing.T) {
	playFrom := "kbm3u8"
	// Feed using \r\n and \n without #
	playURL := "第01集$https://cdn.example.com/01.m3u8\r\n第02集$https://cdn.example.com/02.m3u8\n第03集$https://cdn.example.com/03.m3u8"

	playlists := ParsePlaylists(playFrom, playURL)
	if len(playlists) != 1 {
		t.Fatalf("expected 1 playlist, got %d", len(playlists))
	}

	eps := playlists[0].Episodes
	if len(eps) != 3 {
		t.Fatalf("expected 3 episodes from newline-delimited feed, got %d", len(eps))
	}

	if eps[0].Name != "第01集" || eps[0].URL != "https://cdn.example.com/01.m3u8" {
		t.Errorf("ep1 mismatch: %+v", eps[0])
	}
	if eps[1].Name != "第02集" || eps[1].URL != "https://cdn.example.com/02.m3u8" {
		t.Errorf("ep2 mismatch: %+v", eps[1])
	}
	if eps[2].Name != "第03集" || eps[2].URL != "https://cdn.example.com/03.m3u8" {
		t.Errorf("ep3 mismatch: %+v", eps[2])
	}
}

// MacCMS feeds often start the play list with a separator ("#url#url"), and empty items
// are skipped. Numbering by the raw split index shifted every fallback name by one.
func TestParseEpisodeList_FallbackNumberingIgnoresLeadingSeparator(t *testing.T) {
	episodes := parseEpisodeList("#https://cdn.example.com/1.m3u8#https://cdn.example.com/2.m3u8")
	if len(episodes) != 2 {
		t.Fatalf("expected 2 episodes, got %d", len(episodes))
	}
	if episodes[0].Name != "第01集" {
		t.Errorf("expected first episode to be 第01集, got %q", episodes[0].Name)
	}
	if episodes[1].Name != "第02集" {
		t.Errorf("expected second episode to be 第02集, got %q", episodes[1].Name)
	}

	// Invalid URLs are skipped, so they must not consume a number either.
	episodes = parseEpisodeList("https://cdn.example.com/a.m3u8#ftp://bad/url#https://cdn.example.com/b.m3u8")
	if len(episodes) != 2 {
		t.Fatalf("expected 2 accepted episodes, got %d", len(episodes))
	}
	if episodes[1].Name != "第02集" {
		t.Errorf("expected the second accepted episode to be 第02集, got %q", episodes[1].Name)
	}
}
