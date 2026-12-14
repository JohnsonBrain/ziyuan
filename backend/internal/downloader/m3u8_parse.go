package downloader

import (
	"bufio"
	"crypto/aes"
	"encoding/hex"
	"fmt"
	"net/url"
	"strings"
)

func extractHighestVariantWithAudio(baseURL *url.URL, content string) (string, string, error) {
	scanner := bufio.NewScanner(strings.NewReader(content))
	scanner.Buffer(make([]byte, 64*1024), maxPlaylistBytes+1)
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
	if err := scanner.Err(); err != nil {
		return "", "", fmt.Errorf("scan master playlist: %w", err)
	}

	if candidate == "" {
		return "", "", fmt.Errorf("no valid stream variant found in master playlist")
	}
	return candidate, candidateAudioGroup, nil
}

// extractAudioVariant parses RFC 8216 #EXT-X-MEDIA:TYPE=AUDIO tags to find the matching audio stream playlist URI
func extractAudioVariant(baseURL *url.URL, content string, audioGroupID string) string {
	scanner := bufio.NewScanner(strings.NewReader(content))
	scanner.Buffer(make([]byte, 64*1024), maxPlaylistBytes+1)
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
				if audioGroupID != "" && groupID != audioGroupID {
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

func parseKeyLine(line string, baseURL *url.URL) (keyURL string, iv []byte, err error) {
	attrs := parseHLSAttributes(line)
	switch strings.ToUpper(attrs["METHOD"]) {
	case "NONE":
		return "", nil, nil
	case "AES-128":
	default:
		return "", nil, fmt.Errorf("unsupported HLS encryption method %q", attrs["METHOD"])
	}
	if format := attrs["KEYFORMAT"]; format != "" && !strings.EqualFold(format, "identity") {
		return "", nil, fmt.Errorf("unsupported HLS encryption key format %q", format)
	}
	uri := attrs["URI"]
	if uri == "" {
		return "", nil, fmt.Errorf("AES-128 encryption key is missing its URI")
	}
	keyURL = resolveURL(baseURL, uri)
	if hexIV, ok := attrs["IV"]; ok {
		hexIV = strings.TrimPrefix(hexIV, "0x")
		hexIV = strings.TrimPrefix(hexIV, "0X")
		if hexIV == "" {
			return "", nil, fmt.Errorf("empty AES-128 IV")
		}
		// RFC 8216 Section 5.2: The value of the IV attribute is a hexadecimal-integer.
		// It MUST be padded to the left with zeros to 32 hexadecimal characters (16 octets) if necessary.
		if len(hexIV) < 32 {
			hexIV = strings.Repeat("0", 32-len(hexIV)) + hexIV
		} else if len(hexIV) > 32 {
			return "", nil, fmt.Errorf("AES-128 IV exceeds 128 bits")
		}
		decoded, err := hex.DecodeString(hexIV)
		if err != nil || len(decoded) != aes.BlockSize {
			return "", nil, fmt.Errorf("invalid AES-128 IV %q", attrs["IV"])
		}
		iv = decoded
	}
	return keyURL, iv, nil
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
	if resolved.RawQuery == "" && base.RawQuery != "" && !u.IsAbs() && u.Host == "" && !u.ForceQuery {
		resolved.RawQuery = base.RawQuery
	}
	return resolved.String()
}
