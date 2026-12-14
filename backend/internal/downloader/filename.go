package downloader

import (
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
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
	baseName := s
	ext := ""
	if idx := strings.LastIndex(s, "."); idx != -1 {
		baseName = s[:idx]
		ext = s[idx:]
	}
	upperBase := strings.ToUpper(baseName)
	switch upperBase {
	case "CON", "PRN", "AUX", "NUL",
		"COM1", "COM2", "COM3", "COM4", "COM5", "COM6", "COM7", "COM8", "COM9",
		"LPT1", "LPT2", "LPT3", "LPT4", "LPT5", "LPT6", "LPT7", "LPT8", "LPT9":
		s = "_" + baseName + ext
	}

	// 4. Enforce reasonable max length limit (200 runes) to prevent MAX_PATH filesystem failures
	runes := []rune(s)
	if len(runes) > 200 {
		if ext != "" {
			extRunes := []rune(ext)
			if len(extRunes) < 20 {
				s = string(runes[:200-len(extRunes)]) + ext
			} else {
				s = string(runes[:200])
			}
		} else {
			s = string(runes[:200])
		}
	}

	return strings.TrimSpace(s)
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
		stem := base
		if i > 0 {
			stem = fmt.Sprintf("%s (%d)", base, i)
		}
		key := strings.ToLower(stem)
		if !reserved[key] {
			reserved[key] = true
			return filepath.Join(dir, stem+ext)
		}
	}
}
