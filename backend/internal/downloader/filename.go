package downloader

import (
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"ziyuan-backend/internal/storage"
)

// SanitizeFilename cleanses and sanitizes strings destined for file or directory names.
// It removes illegal path characters, Windows control characters and reserved device names (CON, PRN, AUX, NUL, COM1-9, LPT1-9),
// strips trailing periods and spaces, falls back to a safe default if empty, and truncates overly long names.
func SanitizeFilename(s string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return "unnamed"
	}

	// 1. Filter out control characters (< 32) and OS illegal characters: / \ : * ? " < > |
	var b strings.Builder
	for _, r := range s {
		if r < 32 || r == '/' || r == '\\' || r == ':' || r == '*' || r == '?' || r == '"' || r == '<' || r == '>' || r == '|' {
			b.WriteRune('_')
		} else {
			b.WriteRune(r)
		}
	}
	s = b.String()

	// 2. Trim trailing dots and spaces (Windows restriction causes inaccessible files/folders)
	s = strings.TrimRight(s, ". ")
	if s == "" {
		s = "unnamed"
	}

	// 3. Guard against Windows reserved device names (CON, PRN, AUX, NUL, COM1-9, LPT1-9)
	base, _, _ := strings.Cut(s, ".")
	upperBase := strings.ToUpper(strings.TrimRight(base, " "))
	switch upperBase {
	case "CON", "PRN", "AUX", "NUL",
		"COM1", "COM2", "COM3", "COM4", "COM5", "COM6", "COM7", "COM8", "COM9",
		"LPT1", "LPT2", "LPT3", "LPT4", "LPT5", "LPT6", "LPT7", "LPT8", "LPT9":
		s = "_" + s
	}

	// Keep the old character cap and also bound UTF-8 bytes on Linux volumes.
	ext := filepath.Ext(s)
	if utf8.RuneCountInString(ext) >= 20 {
		ext = ""
	}
	stem := strings.TrimSuffix(s, ext)
	stem = namePrefix(stem, 255-len(ext), 200-utf8.RuneCountInString(ext))
	s = strings.TrimRight(stem+ext, ". ")
	if s == "" {
		return "unnamed"
	}
	return s
}

func namePrefix(s string, maxBytes, maxRunes int) string {
	for i, r := range s {
		if i+utf8.RuneLen(r) > maxBytes || maxRunes == 0 {
			return s[:i]
		}
		maxRunes--
	}
	return s
}

// Leave room for .webm.part even if a task switches source later. Keep the
// episode at the end of a long name and allocate collision suffixes separately.
func outputStem(base, suffix string) string {
	const budget = 255 - len(".webm.part")
	if len(base)+len(suffix) <= budget {
		return base + suffix
	}
	tail := len(base) - 80
	for !utf8.RuneStart(base[tail]) {
		tail++
	}
	end := "…" + base[tail:] + suffix
	return namePrefix(base, budget-len(end), budget) + end
}

// detectVideoExtension determines the output file extension based on the source media URL.
// For direct video containers (.mkv, .webm, .mov, .flv, .avi, .m4v), it preserves their native extension.
// For HLS m3u8 playlists or standard MP4 streams, it defaults to ".mp4".
func detectVideoExtension(rawURL string) string {
	if u, err := url.Parse(rawURL); err == nil {
		path := strings.ToLower(u.Path)
		for _, ext := range []string{".mkv", ".webm", ".mov", ".flv", ".avi", ".m4v", ".mp4"} {
			if strings.HasSuffix(path, ext) {
				return ext
			}
		}
	}
	return ".mp4"
}

func sanitizeFilename(s string) string {
	return SanitizeFilename(s)
}

// Read the directory once per batch. A task owns its output stem even before
// its file exists, and HLS may finish with a different extension.
func seriesOutputStems(db *storage.DB, dir, relativeDir string) (map[string]bool, error) {
	paths, err := db.SeriesOutputPaths(relativeDir)
	if err != nil {
		return nil, err
	}
	reserved := make(map[string]bool, len(paths))
	reserve := func(path string) {
		name := strings.TrimSuffix(strings.ToLower(filepath.Base(path)), ".part")
		reserved[strings.TrimSuffix(name, filepath.Ext(name))] = true
	}
	for _, path := range paths {
		reserve(path)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	for _, entry := range entries {
		reserve(entry.Name())
	}
	return reserved, nil
}

func allocateOutputPath(path string, reserved map[string]bool) string {
	dir, name := filepath.Split(path)
	ext := filepath.Ext(name)
	base := strings.TrimSuffix(name, ext)
	for i := 0; ; i++ {
		suffix := ""
		if i > 0 {
			suffix = fmt.Sprintf(" (%d)", i)
		}
		stem := outputStem(base, suffix)
		key := strings.ToLower(stem)
		if !reserved[key] {
			reserved[key] = true
			return filepath.Join(dir, stem+ext)
		}
	}
}
