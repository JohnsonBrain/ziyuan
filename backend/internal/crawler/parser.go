package crawler

import (
	"bytes"
	"encoding/json"
	"encoding/xml"
	"fmt"
	"html"
	"io"
	"slices"
	"sort"
	"strings"

	"ziyuan-backend/internal/model"
)

// ParsePlaylists parses MacCMS vod_play_from and vod_play_url strings into structured Playlists,
// intelligently ranking direct playable M3U8/MP4 streams with complete episodes to the front.
func ParsePlaylists(playFromStr, playURLStr string) []model.Playlist {
	if strings.TrimSpace(playURLStr) == "" {
		return nil
	}

	fromParts := strings.Split(playFromStr, "$$$")
	urlParts := strings.Split(playURLStr, "$$$")

	var playlists []model.Playlist

	for i, urlGroup := range urlParts {
		urlGroup = strings.TrimSpace(urlGroup)
		if urlGroup == "" {
			continue
		}

		from := "default"
		if i < len(fromParts) && strings.TrimSpace(fromParts[i]) != "" {
			from = strings.TrimSpace(fromParts[i])
		}

		playerName := friendlyPlayerName(from)
		episodes := parseEpisodeList(urlGroup)
		if len(episodes) > 0 {
			playlists = append(playlists, model.Playlist{
				From:       from,
				PlayerName: playerName,
				Episodes:   episodes,
			})
		}
	}

	// Smart rank playlists: direct playable m3u8/mp4 lines with complete episodes are sorted to the front
	sort.SliceStable(playlists, func(i, j int) bool {
		return calcPlaylistScore(playlists[i]) > calcPlaylistScore(playlists[j])
	})

	return playlists
}

// calcPlaylistScore calculates a priority score for a playlist to place the most reliable, direct streams first
func calcPlaylistScore(pl model.Playlist) int {
	score := 0
	lowerFrom := strings.ToLower(pl.From)

	// 1. Direct stream bonus by from tag
	if strings.Contains(lowerFrom, "m3u8") {
		score += 1000
	} else if strings.Contains(lowerFrom, "mp4") {
		score += 800
	} else if strings.Contains(lowerFrom, "iframe") || strings.Contains(lowerFrom, "parse") {
		score -= 500
	}

	// 2. Sample episodes to check if URLs are direct media stream links
	m3u8Count := 0
	mp4Count := 0
	checkCount := len(pl.Episodes)
	if checkCount > 5 {
		checkCount = 5
	}
	for i := 0; i < checkCount; i++ {
		lowerURL := strings.ToLower(pl.Episodes[i].URL)
		if strings.Contains(lowerURL, ".m3u8") {
			m3u8Count++
		} else if strings.Contains(lowerURL, ".mp4") || strings.Contains(lowerURL, ".mkv") {
			mp4Count++
		} else if strings.Contains(lowerURL, ".html") || strings.Contains(lowerURL, ".htm") {
			score -= 200
		}
	}

	if m3u8Count > 0 {
		score += 1500 + m3u8Count*100
	} else if mp4Count > 0 {
		score += 1200 + mp4Count*100
	}

	// 3. Completeness bonus (more episodes = likely full release rather than single trailer/preview)
	epBonus := len(pl.Episodes) * 10
	if epBonus > 500 {
		epBonus = 500
	}
	score += epBonus

	return score
}

func parseEpisodeList(rawList string) []model.Episode {
	// Normalize newline separators (used by some MacCMS themes/feed creators) to '#'
	normalized := strings.ReplaceAll(rawList, "\r\n", "#")
	normalized = strings.ReplaceAll(normalized, "\n", "#")
	normalized = strings.ReplaceAll(normalized, "\r", "#")
	episodesRaw := strings.Split(normalized, "#")
	var episodes []model.Episode

	for _, item := range episodesRaw {
		item = strings.TrimSpace(item)
		if item == "" {
			continue
		}

		var name, targetURL string
		if strings.Contains(item, "$") {
			parts := strings.Split(item, "$")
			name = strings.TrimSpace(parts[0])

			// Locate the section that represents the actual media URL (starts with http:// or https://)
			for _, p := range parts[1:] {
				p = strings.TrimSpace(p)
				if strings.HasPrefix(p, "http://") || strings.HasPrefix(p, "https://") {
					targetURL = p
					break
				}
			}

			// In case the format is inverted (url$name)
			if targetURL == "" {
				if strings.HasPrefix(name, "http://") || strings.HasPrefix(name, "https://") {
					targetURL = name
					if len(parts) > 1 {
						name = strings.TrimSpace(parts[1])
					}
				}
			}
		} else {
			targetURL = item
		}

		// Fallback name if missing or same as url. Number by the position among accepted
		// episodes (len(episodes)+1), not by the raw split index: playlists commonly start
		// with "#", and empty items are skipped, which used to shift names by one.
		if name == "" || strings.HasPrefix(name, "http://") || strings.HasPrefix(name, "https://") {
			name = fmt.Sprintf("第%02d集", len(episodes)+1)
		}

		// Decode HTML entities (e.g. &amp; in query strings or &#39; in titles)
		name = html.UnescapeString(name)
		targetURL = html.UnescapeString(targetURL)

		// Ensure url is valid
		if strings.HasPrefix(targetURL, "http://") || strings.HasPrefix(targetURL, "https://") {
			episodes = append(episodes, model.Episode{
				Name: name,
				URL:  targetURL,
			})
		}
	}
	return episodes
}

func friendlyPlayerName(from string) string {
	lower := strings.ToLower(from)
	switch {
	case strings.Contains(lower, "m3u8"):
		return strings.ToUpper(from) + " 高清播放"
	case strings.Contains(lower, "mp4"):
		return strings.ToUpper(from) + " MP4直链"
	case strings.Contains(lower, "yun"):
		return "云播放线"
	case strings.Contains(lower, "vip"):
		return "VIP极速线"
	default:
		return strings.ToUpper(from) + " 专线"
	}
}

type xmlDD struct {
	Flag string `xml:"flag,attr"`
	Text string `xml:",chardata"`
}

type xmlDL struct {
	DD []xmlDD `xml:"dd"`
}

type xmlVideo struct {
	ID       string `xml:"id"`
	Name     string `xml:"name"`
	Type     string `xml:"type"`
	Pic      string `xml:"pic"`
	Lang     string `xml:"lang"`
	Area     string `xml:"area"`
	Year     string `xml:"year"`
	State    string `xml:"state"`
	Note     string `xml:"note"`
	Actor    string `xml:"actor"`
	Director string `xml:"director"`
	DL       xmlDL  `xml:"dl"`
	Des      string `xml:"des"`
}

type xmlList struct {
	Page        int        `xml:"page,attr"`
	PageCount   int        `xml:"pagecount,attr"`
	PageSize    int        `xml:"pagesize,attr"`
	RecordCount *int       `xml:"recordcount,attr"`
	Videos      []xmlVideo `xml:"video"`
}

func readCMSVideos(reader io.Reader) ([]model.CMSVodItem, error) {
	const maxBody = 8 * 1024 * 1024
	body, err := io.ReadAll(io.LimitReader(reader, maxBody+1))
	if err != nil {
		return nil, err
	}
	if len(body) > maxBody {
		return nil, fmt.Errorf("CMS response exceeds 8 MiB")
	}
	body = bytes.TrimSpace(bytes.TrimPrefix(body, []byte("\xef\xbb\xbf")))
	var videos []model.CMSVodItem
	if bytes.HasPrefix(body, []byte("<")) {
		response, err := ParseXMLCMSResponse(body)
		if err != nil {
			return nil, err
		}
		videos = response.List
	} else {
		var response struct {
			Code json.RawMessage    `json:"code"`
			List []model.CMSVodItem `json:"list"`
		}
		if err := decodeCMSJSON(body, &response); err != nil {
			return nil, err
		}
		if response.List == nil || !successfulCMSCode(response.Code) {
			return nil, fmt.Errorf("invalid CMS list response")
		}
		videos = response.List
	}
	valid := slices.DeleteFunc(videos, func(video model.CMSVodItem) bool {
		return !validCMSVideoID(video.VodID) || strings.TrimSpace(video.VodName) == ""
	})
	if len(videos) > 0 && len(valid) == 0 {
		return nil, fmt.Errorf("CMS list has no usable video records")
	}
	const maxSafeInteger = 1<<53 - 1
	for index := range valid {
		if id, numeric := valid[index].VodID.(json.Number); numeric {
			if value, err := id.Int64(); err != nil || value > maxSafeInteger {
				valid[index].VodID = id.String()
			}
		}
	}
	return valid, nil
}

func decodeCMSJSON(body []byte, target any) error {
	decoder := json.NewDecoder(bytes.NewReader(body))
	decoder.UseNumber()
	if err := decoder.Decode(target); err != nil {
		return err
	}
	if len(bytes.TrimSpace(body[decoder.InputOffset():])) != 0 {
		return fmt.Errorf("unexpected data after CMS response")
	}
	return nil
}

func successfulCMSCode(code json.RawMessage) bool {
	switch string(code) {
	case "", "1", "200", `"1"`, `"200"`:
		return true
	}
	return false
}

func validCMSVideoID(value any) bool {
	switch id := value.(type) {
	case string:
		return strings.TrimSpace(id) != ""
	case json.Number:
		return !strings.ContainsAny(id.String(), ".eE-")
	}
	return false
}

func parseXMLList(data []byte) (*xmlList, error) {
	var feed struct {
		XMLName xml.Name
		List    *xmlList   `xml:"list"`
		Videos  []xmlVideo `xml:"video"`
	}
	if err := xml.Unmarshal(data, &feed); err != nil {
		return nil, err
	}
	if feed.XMLName.Local == "root" && len(feed.Videos) > 0 && (feed.List == nil || len(feed.List.Videos) == 0) {
		return &xmlList{Videos: feed.Videos}, nil
	}
	if (feed.XMLName.Local != "rss" && feed.XMLName.Local != "root") || feed.List == nil {
		return nil, fmt.Errorf("missing CMS XML list")
	}
	count := feed.List.RecordCount
	if (count != nil && *count < 0) || (len(feed.List.Videos) == 0 && (count == nil || *count != 0)) {
		return nil, fmt.Errorf("invalid CMS XML record count")
	}
	return feed.List, nil
}

// ParseXMLCMSResponse parses legacy MacCMS XML/RSS API responses into standard CMSResponse
func ParseXMLCMSResponse(data []byte) (*model.CMSResponse, error) {
	list, err := parseXMLList(data)
	if err != nil {
		return nil, err
	}
	return convertXMLVideosToCMSResponse(list.Videos), nil
}

func convertXMLVideosToCMSResponse(videos []xmlVideo) *model.CMSResponse {
	var list []model.CMSVodItem
	for _, v := range videos {
		remarks := strings.TrimSpace(v.Note)
		if remarks == "" {
			remarks = strings.TrimSpace(v.State)
		}

		var playFroms []string
		var playURLs []string
		for _, dd := range v.DL.DD {
			flag := strings.TrimSpace(dd.Flag)
			if flag == "" {
				flag = "default"
			}
			playFroms = append(playFroms, flag)
			playURLs = append(playURLs, strings.TrimSpace(dd.Text))
		}

		list = append(list, model.CMSVodItem{
			VodID:       v.ID,
			VodName:     strings.TrimSpace(v.Name),
			TypeName:    strings.TrimSpace(v.Type),
			VodPic:      strings.TrimSpace(v.Pic),
			VodActor:    strings.TrimSpace(v.Actor),
			VodDirector: strings.TrimSpace(v.Director),
			VodRemarks:  remarks,
			VodArea:     strings.TrimSpace(v.Area),
			VodLang:     strings.TrimSpace(v.Lang),
			VodYear:     strings.TrimSpace(v.Year),
			VodContent:  strings.TrimSpace(v.Des),
			VodPlayFrom: strings.Join(playFroms, "$$$"),
			VodPlayURL:  strings.Join(playURLs, "$$$"),
		})
	}

	return &model.CMSResponse{
		Code:  1,
		Msg:   "xml parsed",
		Total: len(list),
		List:  list,
	}
}
