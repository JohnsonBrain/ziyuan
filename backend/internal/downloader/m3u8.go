package downloader

import (
	"bufio"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// maxPlaylistBytes caps how much of a playlist response is read into memory.
const maxPlaylistBytes = 8 << 20

// maxSegments bounds a single playlist so a hostile source cannot force the
// downloader to allocate millions of SegmentInfo entries and matching channels.
const maxSegments = 100000

// SegmentInfo contains information for downloading a single TS segment
type SegmentInfo struct {
	Index         int
	URL           string
	Duration      float64
	KeyURL        string
	IV            []byte
	Discontinuity bool
}

// M3U8Playlist contains parsed playlist info
type M3U8Playlist struct {
	Segments         []SegmentInfo
	AudioPlaylist    *M3U8Playlist // Optional separate audio playlist from master playlist
	IsLive           bool
	TotalSecs        float64
	KeyMap           map[string][]byte // KeyURL -> KeyBytes cache
	HasDiscontinuity bool
}

// ParseM3U8 fetches and parses an M3U8 playlist, recursively resolving master playlists if needed (max depth: 3)
func ParseM3U8(ctx context.Context, client *http.Client, m3u8URL string) (*M3U8Playlist, error) {
	return parseM3U8WithDepth(ctx, client, m3u8URL, 0)
}

func parseM3U8WithDepth(ctx context.Context, client *http.Client, m3u8URL string, depth int) (*M3U8Playlist, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if depth > 3 {
		return nil, fmt.Errorf("master playlist recursion depth exceeded (max 3): circular or deeply nested playlists")
	}

	req, err := http.NewRequestWithContext(ctx, "GET", m3u8URL, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "Mozilla/5.0")

	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("fetch m3u8 failed with status %d", resp.StatusCode)
	}

	// A playlist is a few kilobytes; cap the read so a hostile source cannot stream
	// gigabytes into memory.
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxPlaylistBytes))
	if err != nil {
		return nil, err
	}

	baseURL, err := url.Parse(m3u8URL)
	if err != nil {
		return nil, err
	}

	content := strings.ReplaceAll(string(body), "\r", "")

	// Check if this is a master playlist (#EXT-X-STREAM-INF)
	if strings.Contains(content, "#EXT-X-STREAM-INF") {
		variantURL, audioGroupID, err := extractHighestVariantWithAudio(baseURL, content)
		if err != nil {
			return nil, err
		}
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		// Recursively parse the selected stream playlist with incremented depth
		videoPlaylist, err := parseM3U8WithDepth(ctx, client, variantURL, depth+1)
		if err != nil {
			return nil, err
		}

		// Check for separate audio playlist (#EXT-X-MEDIA:TYPE=AUDIO)
		audioURL := extractAudioVariant(baseURL, content, audioGroupID)
		if audioURL != "" && audioURL != variantURL {
			audioPlaylist, err := parseM3U8WithDepth(ctx, client, audioURL, depth+1)
			if err == nil && audioPlaylist != nil && len(audioPlaylist.Segments) > 0 {
				videoPlaylist.AudioPlaylist = audioPlaylist
			}
		}

		return videoPlaylist, nil
	}

	// Media playlist
	playlist := &M3U8Playlist{
		KeyMap: make(map[string][]byte),
		IsLive: !strings.Contains(content, "#EXT-X-ENDLIST"),
	}

	scanner := bufio.NewScanner(strings.NewReader(content))
	var currentKeyURL string
	var currentIV []byte
	var currentMapURL string
	var currentDuration float64
	var mediaSeq uint64 = 0
	var pendingDiscontinuity bool
	var rawPlaylistCount int = 0
	segIdx := 0

	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}

		if strings.HasPrefix(line, "#EXT-X-DISCONTINUITY") {
			playlist.HasDiscontinuity = true
			pendingDiscontinuity = true
		} else if strings.HasPrefix(line, "#EXT-X-MEDIA-SEQUENCE:") {
			seqStr := strings.TrimSpace(strings.TrimPrefix(line, "#EXT-X-MEDIA-SEQUENCE:"))
			fmt.Sscanf(seqStr, "%d", &mediaSeq)
		} else if strings.HasPrefix(line, "#EXT-X-KEY:") {
			keyURL, iv := parseKeyLine(line, baseURL)
			currentKeyURL = keyURL
			currentIV = iv
		} else if strings.HasPrefix(line, "#EXT-X-MAP:") {
			// RFC 8216 Section 4.3.2.5 Media Initialization Section (fMP4/CMAF init.mp4)
			currentMapURL = parseMapLine(line, baseURL)
		} else if strings.HasPrefix(line, "#EXTINF:") {
			// Extract duration
			durStr := strings.TrimPrefix(line, "#EXTINF:")
			if idx := strings.Index(durStr, ","); idx != -1 {
				durStr = durStr[:idx]
			}
			var dur float64
			fmt.Sscanf(durStr, "%f", &dur)
			currentDuration = dur
			playlist.TotalSecs += dur
		} else if !strings.HasPrefix(line, "#") {
			// This line is a segment URI in the raw playlist
			rawSegNum := mediaSeq + uint64(rawPlaylistCount)
			rawPlaylistCount++

			segURL := resolveURL(baseURL, line)
			if isAdSegmentURL(segURL) {
				pendingDiscontinuity = false
				continue
			}

			iv := currentIV
			if currentKeyURL != "" && len(iv) == 0 {
				// According to RFC 8216 Section 5.2: If the EXT-X-KEY tag has the KEYFORMAT "identity"
				// and the IV attribute is not present, the sequence number of the media segment MUST
				// be used as the IV (represented as a 128-bit big-endian integer: mediaSeq + rawPlaylistIndex).
				iv = make([]byte, 16)
				binary.BigEndian.PutUint64(iv[8:], rawSegNum)
			}

			if segIdx >= maxSegments {
				return nil, fmt.Errorf("playlist exceeds the maximum of %d segments", maxSegments)
			}

			playlist.Segments = append(playlist.Segments, SegmentInfo{
				Index:         segIdx,
				URL:           segURL,
				Duration:      currentDuration,
				KeyURL:        currentKeyURL,
				IV:            iv,
				Discontinuity: pendingDiscontinuity,
			})
			pendingDiscontinuity = false
			segIdx++
		}
	}

	if len(playlist.Segments) == 0 {
		return nil, fmt.Errorf("no media segments found in m3u8")
	}

	// If fMP4 Media Initialization Section is present, prepend as index 0 header
	if currentMapURL != "" {
		iv := currentIV
		if currentKeyURL != "" && len(iv) == 0 {
			iv = make([]byte, 16)
		}
		var fullSegments []SegmentInfo
		fullSegments = append(fullSegments, SegmentInfo{
			Index:    0,
			URL:      currentMapURL,
			Duration: 0,
			KeyURL:   currentKeyURL,
			IV:       iv,
		})
		for i, seg := range playlist.Segments {
			seg.Index = i + 1
			fullSegments = append(fullSegments, seg)
		}
		playlist.Segments = fullSegments
	}

	// Pre-fetch all encryption keys if present
	for _, seg := range playlist.Segments {
		if seg.KeyURL != "" {
			if _, exists := playlist.KeyMap[seg.KeyURL]; !exists {
				keyBytes, err := fetchKey(ctx, client, seg.KeyURL)
				if err != nil {
					return nil, fmt.Errorf("failed to fetch AES key from %s: %w", seg.KeyURL, err)
				}
				playlist.KeyMap[seg.KeyURL] = keyBytes
			}
		}
	}

	return playlist, nil
}

func extractHighestVariantWithAudio(baseURL *url.URL, content string) (string, string, error) {
	scanner := bufio.NewScanner(strings.NewReader(content))
	var candidate string
	var candidateAudioGroup string
	var maxBandwidth int64

	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if strings.HasPrefix(line, "#EXT-X-STREAM-INF:") {
			var bw int64
			var audioGroup string
			attrs := parseHLSAttributes(line)
			if bStr, ok := attrs["BANDWIDTH"]; ok {
				fmt.Sscanf(bStr, "%d", &bw)
			}
			if aStr, ok := attrs["AUDIO"]; ok {
				audioGroup = aStr
			}

			for scanner.Scan() {
				uriLine := strings.TrimSpace(scanner.Text())
				if uriLine == "" || strings.HasPrefix(uriLine, "#") {
					continue
				}
				if candidate == "" || bw > maxBandwidth {
					candidate = resolveURL(baseURL, uriLine)
					candidateAudioGroup = audioGroup
					maxBandwidth = bw
				}
				break
			}
		}
	}

	if candidate == "" {
		return "", "", fmt.Errorf("no valid stream variant found in master playlist")
	}
	return candidate, candidateAudioGroup, nil
}

// extractAudioVariant parses RFC 8216 #EXT-X-MEDIA:TYPE=AUDIO tags to find the matching audio stream playlist URI
func extractAudioVariant(baseURL *url.URL, content string, audioGroupID string) string {
	scanner := bufio.NewScanner(strings.NewReader(content))
	var defaultCandidate string
	var firstCandidate string

	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if strings.HasPrefix(line, "#EXT-X-MEDIA:") {
			attrs := parseHLSAttributes(line)
			if strings.EqualFold(attrs["TYPE"], "AUDIO") {
				uri := attrs["URI"]
				if uri == "" {
					continue
				}
				resolved := resolveURL(baseURL, uri)
				groupID := attrs["GROUP-ID"]

				// If specific audio group is requested, check if matches
				if audioGroupID != "" && groupID != "" && groupID != audioGroupID {
					continue
				}

				if strings.EqualFold(attrs["DEFAULT"], "YES") || strings.EqualFold(attrs["AUTOSELECT"], "YES") {
					defaultCandidate = resolved
					break
				}
				if firstCandidate == "" {
					firstCandidate = resolved
				}
			}
		}
	}

	if defaultCandidate != "" {
		return defaultCandidate
	}
	return firstCandidate
}

var adURLKeywords = []string{
	"/advert/", "/advertisement/", "/guanggao/",
	"/adjump/", "/commercial/", "/openad/", "/ads/",
	"doubleclick.net", "googlesyndication.com",
}

// isAdSegmentURL inspects segment URLs to identify and filter out known injected ad clips
func isAdSegmentURL(rawURL string) bool {
	lower := strings.ToLower(rawURL)
	if u, err := url.Parse(lower); err == nil {
		host := u.Hostname()
		labels := strings.Split(host, ".")
		for _, label := range labels {
			if label == "ad" || label == "ads" || label == "advert" || label == "adserver" {
				return true
			}
		}
	}
	for _, kw := range adURLKeywords {
		if strings.Contains(lower, kw) {
			return true
		}
	}
	return false
}

// parseHLSAttributes parses RFC 8216 tag attributes safely, respecting commas within double-quoted strings
func parseHLSAttributes(line string) map[string]string {
	attrs := make(map[string]string)
	if idx := strings.Index(line, ":"); idx != -1 {
		line = line[idx+1:]
	}
	line = strings.TrimSpace(line)

	var parts []string
	var sb strings.Builder
	inQuotes := false

	for _, r := range line {
		if r == '"' {
			inQuotes = !inQuotes
			sb.WriteRune(r)
		} else if r == ',' && !inQuotes {
			parts = append(parts, strings.TrimSpace(sb.String()))
			sb.Reset()
		} else {
			sb.WriteRune(r)
		}
	}
	if sb.Len() > 0 {
		parts = append(parts, strings.TrimSpace(sb.String()))
	}

	for _, part := range parts {
		if eqIdx := strings.Index(part, "="); eqIdx != -1 {
			k := strings.TrimSpace(part[:eqIdx])
			v := strings.TrimSpace(part[eqIdx+1:])
			v = strings.Trim(v, "\"")
			attrs[k] = v
		}
	}
	return attrs
}

func parseKeyLine(line string, baseURL *url.URL) (keyURL string, iv []byte) {
	attrs := parseHLSAttributes(line)
	if strings.ToUpper(attrs["METHOD"]) == "NONE" {
		return "", nil
	}
	if uri, ok := attrs["URI"]; ok && uri != "" {
		keyURL = resolveURL(baseURL, uri)
	}
	if hexIV, ok := attrs["IV"]; ok && hexIV != "" {
		hexIV = strings.TrimPrefix(hexIV, "0x")
		hexIV = strings.TrimPrefix(hexIV, "0X")
		// RFC 8216 Section 5.2: The value of the IV attribute is a hexadecimal-integer.
		// It MUST be padded to the left with zeros to 32 hexadecimal characters (16 octets) if necessary.
		if len(hexIV) < 32 {
			hexIV = strings.Repeat("0", 32-len(hexIV)) + hexIV
		} else if len(hexIV) > 32 {
			hexIV = hexIV[len(hexIV)-32:]
		}
		if decoded, err := hex.DecodeString(hexIV); err == nil && len(decoded) == aes.BlockSize {
			iv = decoded
		}
	}
	return keyURL, iv
}

func parseMapLine(line string, baseURL *url.URL) string {
	attrs := parseHLSAttributes(line)
	if uri, ok := attrs["URI"]; ok && uri != "" {
		return resolveURL(baseURL, uri)
	}
	return ""
}

func resolveURL(base *url.URL, relative string) string {
	u, err := url.Parse(relative)
	if err != nil {
		return relative
	}
	resolved := base.ResolveReference(u)
	// Preserve CDN authentication and expiry tokens on relative segments
	if resolved.RawQuery == "" && base.RawQuery != "" && !u.IsAbs() {
		resolved.RawQuery = base.RawQuery
	}
	return resolved.String()
}

func fetchKey(ctx context.Context, client *http.Client, keyURL string) ([]byte, error) {
	maxRetries := 3
	var lastErr error

	for attempt := 0; attempt < maxRetries; attempt++ {
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		default:
		}

		if attempt > 0 {
			backoff := time.Duration(200*(1<<(attempt-1))) * time.Millisecond
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-time.After(backoff):
			}
		}

		req, err := http.NewRequestWithContext(ctx, "GET", keyURL, nil)
		if err != nil {
			lastErr = err
			continue
		}
		req.Header.Set("User-Agent", "Mozilla/5.0")

		resp, err := client.Do(req)
		if err != nil {
			lastErr = err
			continue
		}

		if resp.StatusCode != http.StatusOK {
			resp.Body.Close()
			lastErr = fmt.Errorf("status %d", resp.StatusCode)
			continue
		}

		// An AES-128 key is exactly 16 bytes; the cap only guards against absurd responses.
		key, err := io.ReadAll(io.LimitReader(resp.Body, 1024))
		resp.Body.Close()
		if err != nil {
			lastErr = err
			continue
		}

		if len(key) != 16 {
			lastErr = fmt.Errorf("invalid AES-128 key length: %d (expected 16)", len(key))
			continue
		}

		return key, nil
	}

	return nil, fmt.Errorf("failed to fetch AES key after %d attempts: %w", maxRetries, lastErr)
}

// DecryptAES128 decrypts data using AES-128-CBC
func DecryptAES128(ciphertext, key, iv []byte) ([]byte, error) {
	if len(ciphertext)%aes.BlockSize != 0 {
		return nil, fmt.Errorf("ciphertext is not a multiple of the block size")
	}

	if len(iv) != aes.BlockSize {
		return nil, fmt.Errorf("invalid AES-128 IV length: %d (expected %d)", len(iv), aes.BlockSize)
	}

	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}

	mode := cipher.NewCBCDecrypter(block, iv)
	plaintext := make([]byte, len(ciphertext))
	mode.CryptBlocks(plaintext, ciphertext)

	// PKCS#7 unpadding
	if len(plaintext) > 0 {
		padding := int(plaintext[len(plaintext)-1])
		if padding > 0 && padding <= aes.BlockSize && len(plaintext) >= padding {
			valid := true
			for i := len(plaintext) - padding; i < len(plaintext); i++ {
				if int(plaintext[i]) != padding {
					valid = false
					break
				}
			}
			if valid {
				plaintext = plaintext[:len(plaintext)-padding]
			}
		}
	}

	return plaintext, nil
}
