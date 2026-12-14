package downloader

import (
	"bufio"
	"context"
	"encoding/binary"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
)

// maxPlaylistBytes caps how much of a playlist response is read into memory.
const maxPlaylistBytes = 8 << 20

// maxSegments bounds a single playlist so a hostile source cannot force the
// downloader to allocate millions of SegmentInfo entries and matching channels.
const maxSegments = 100000

// SegmentInfo contains information for downloading a single TS segment
type SegmentInfo struct {
	Index          int
	URL            string
	Duration       float64
	KeyURL         string
	IV             []byte
	Discontinuity  bool
	Initialization bool
	Range          *byteRange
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
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxPlaylistBytes+1))
	if err != nil {
		return nil, err
	}
	if len(body) > maxPlaylistBytes {
		return nil, fmt.Errorf("playlist exceeds the maximum size of %d bytes", maxPlaylistBytes)
	}

	baseURL, err := url.Parse(m3u8URL)
	if err != nil {
		return nil, err
	}
	if resp.Request != nil && resp.Request.URL != nil {
		baseURL = resp.Request.URL
	}

	content := strings.TrimPrefix(strings.ReplaceAll(string(body), "\r", ""), "\xef\xbb\xbf")
	firstLine, _, _ := strings.Cut(content, "\n")
	if strings.TrimSpace(firstLine) != "#EXTM3U" {
		return nil, fmt.Errorf("invalid m3u8 response: missing #EXTM3U header")
	}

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
		var audioURL string
		if audioGroupID != "" {
			audioURL = extractAudioVariant(baseURL, content, audioGroupID)
		}
		if audioURL != "" && audioURL != variantURL {
			audioPlaylist, err := parseM3U8WithDepth(ctx, client, audioURL, depth+1)
			if err != nil {
				return nil, fmt.Errorf("parse separate audio playlist: %w", err)
			}
			videoPlaylist.AudioPlaylist = audioPlaylist
		}

		return videoPlaylist, nil
	}

	// Media playlist
	playlist := &M3U8Playlist{
		KeyMap: make(map[string][]byte),
		IsLive: !strings.Contains(content, "#EXT-X-ENDLIST"),
	}

	scanner := bufio.NewScanner(strings.NewReader(content))
	scanner.Buffer(make([]byte, 64*1024), maxPlaylistBytes+1)
	var currentKeyURL string
	var currentIV []byte
	var pendingMap *SegmentInfo
	var previousMap, previousMedia SegmentInfo
	var pendingRange string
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

		if line == "#EXT-X-DISCONTINUITY" {
			playlist.HasDiscontinuity = true
			pendingDiscontinuity = true
		} else if strings.HasPrefix(line, "#EXT-X-MEDIA-SEQUENCE:") {
			seqStr := strings.TrimSpace(strings.TrimPrefix(line, "#EXT-X-MEDIA-SEQUENCE:"))
			fmt.Sscanf(seqStr, "%d", &mediaSeq)
		} else if strings.HasPrefix(line, "#EXT-X-KEY:") {
			keyURL, iv, err := parseKeyLine(line, baseURL)
			if err != nil {
				return nil, err
			}
			currentKeyURL = keyURL
			currentIV = iv
		} else if spec, ok := strings.CutPrefix(line, "#EXT-X-BYTERANGE:"); ok {
			if spec == "" || pendingRange != "" {
				return nil, fmt.Errorf("invalid pending HLS byte range")
			}
			pendingRange = spec
		} else if strings.HasPrefix(line, "#EXT-X-MAP:") {
			// RFC 8216 Section 4.3.2.5 Media Initialization Section (fMP4/CMAF init.mp4)
			mapURL := parseMapLine(line, baseURL)
			if mapURL == "" {
				return nil, fmt.Errorf("initialization section is missing its URI")
			}
			iv := currentIV
			if currentKeyURL != "" && len(iv) == 0 {
				iv = make([]byte, 16)
			}
			pendingMap = &SegmentInfo{URL: mapURL, KeyURL: currentKeyURL, IV: iv, Initialization: true}
			if spec, ok := parseHLSAttributes(line)["BYTERANGE"]; ok {
				pendingMap.Range, err = parseByteRange(spec, mapURL, previousMap)
				if err != nil {
					return nil, err
				}
			}
			previousMap = *pendingMap
		} else if strings.HasPrefix(line, "#EXTINF:") {
			// Extract duration
			durStr := strings.TrimPrefix(line, "#EXTINF:")
			if idx := strings.Index(durStr, ","); idx != -1 {
				durStr = durStr[:idx]
			}
			var dur float64
			fmt.Sscanf(durStr, "%f", &dur)
			currentDuration = dur
		} else if !strings.HasPrefix(line, "#") {
			// This line is a segment URI in the raw playlist
			rawSegNum := mediaSeq + uint64(rawPlaylistCount)
			rawPlaylistCount++

			segURL := resolveURL(baseURL, line)
			var span *byteRange
			if pendingRange != "" {
				span, err = parseByteRange(pendingRange, segURL, previousMedia)
				if err != nil {
					return nil, err
				}
				pendingRange = ""
			}
			previousMedia = SegmentInfo{URL: segURL, Range: span}
			if isAdSegmentURL(segURL) {
				currentDuration = 0
				continue
			}
			if pendingMap != nil {
				pendingMap.Index = segIdx
				playlist.Segments = append(playlist.Segments, *pendingMap)
				segIdx++
				pendingMap = nil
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
				Range:         span,
				Duration:      currentDuration,
				KeyURL:        currentKeyURL,
				IV:            iv,
				Discontinuity: pendingDiscontinuity,
			})
			playlist.TotalSecs += currentDuration
			currentDuration = 0
			pendingDiscontinuity = false
			segIdx++
		}
	}
	if err := scanner.Err(); err != nil {
		return nil, fmt.Errorf("scan media playlist: %w", err)
	}
	if pendingRange != "" {
		return nil, fmt.Errorf("HLS byte range missing segment URI")
	}

	if len(playlist.Segments) == 0 {
		return nil, fmt.Errorf("no media segments found in m3u8")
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
