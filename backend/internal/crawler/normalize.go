package crawler

import (
	"fmt"
	"html"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"ziyuan-backend/internal/model"
)

func chineseNumberToInt(s string) (int, bool) {
	s = strings.TrimSpace(s)
	if n, err := strconv.Atoi(s); err == nil && n > 0 {
		return n, true
	}
	switch s {
	case "一":
		return 1, true
	case "二", "两":
		return 2, true
	case "三":
		return 3, true
	case "四":
		return 4, true
	case "五":
		return 5, true
	case "六":
		return 6, true
	case "七":
		return 7, true
	case "八":
		return 8, true
	case "九":
		return 9, true
	case "十":
		return 10, true
	case "十一":
		return 11, true
	case "十二":
		return 12, true
	}
	return 0, false
}

// normalizeSeasonTitle harmonizes variations like "第二季", "第二部", "Season 2", "S02" into "第2季"
func normalizeSeasonTitle(s string) string {
	// 1. English season tags: "Season 2" or "S02" -> "第2季"
	s = reSeasonEn.ReplaceAllString(s, "第${1}季")

	// 2. Chinese season/part tags: "第二季", "第2季", "第二部", "第2部" -> "第2季"
	s = reSeasonCnWord.ReplaceAllStringFunc(s, func(matched string) string {
		sub := reSeasonCnWord.FindStringSubmatch(matched)
		if len(sub) >= 2 {
			if n, ok := chineseNumberToInt(sub[1]); ok {
				return fmt.Sprintf("第%d季", n)
			}
		}
		return matched
	})

	return s
}

func normalizeTitle(t string) string {
	rawClean := strings.ToLower(strings.TrimSpace(t))
	if rawClean == "" {
		return ""
	}

	// 1. Remove bracketed metadata tags like "(2023)", "【4K国语】", "[腾讯版]"
	cleaned := reBracketsContent.ReplaceAllString(rawClean, "")
	// 2. Remove common resolution, language, and version tags
	cleaned = reTags.ReplaceAllString(cleaned, "")
	// 3. Normalize season/part designations so cross-site variations merge cleanly
	cleaned = normalizeSeasonTitle(cleaned)
	// 4. Remove standalone release years like "三体 2023" -> "三体"
	cleaned = reYear.ReplaceAllString(cleaned, "")
	// 5. Remove all punctuation, whitespace, and symbols
	cleaned = rePunct.ReplaceAllString(cleaned, "")

	// Safety fallback: if title was purely a number (e.g. "1917" or "2012") or symbols, preserve basic clean
	if cleaned == "" {
		return rePunct.ReplaceAllString(rawClean, "")
	}
	return cleaned
}

func cleanHTML(s string) string {
	if strings.TrimSpace(s) == "" {
		return ""
	}
	// Normalize common block break tags to newlines before stripping remaining HTML
	s = strings.ReplaceAll(s, "<p>", "")
	s = strings.ReplaceAll(s, "</p>", "\n")
	s = strings.ReplaceAll(s, "<br>", "\n")
	s = strings.ReplaceAll(s, "<br/>", "\n")
	s = strings.ReplaceAll(s, "<br />", "\n")
	s = strings.ReplaceAll(s, "</div>", "\n")

	// Strip all remaining HTML tags (like <span>, <font>, <div>, <a>, etc.)
	s = reHTMLTags.ReplaceAllString(s, "")

	// Decode all HTML entities (&nbsp;, &quot;, &amp;, &lt;, &gt;, &#...;, etc.)
	s = html.UnescapeString(s)

	// Clean up carriage returns and collapse multiple empty lines
	s = strings.ReplaceAll(s, "\r", "")
	lines := strings.Split(s, "\n")
	var validLines []string
	for _, l := range lines {
		l = strings.TrimSpace(l)
		if l != "" {
			validLines = append(validLines, l)
		}
	}
	return strings.Join(validLines, "\n\n")
}

// sortSourcesByQuality ranks aggregated sources by responsiveness and stream completeness:
// 1. Responsive sources with measured latency (LatencyMs > 0), sorted ascending by latency (fastest first).
// 2. Untested candidate sources (LatencyMs <= 0).
// 3. Completeness bonus: Sources with "4K", "1080P", "完结", or "全集" in VodRemarks get a priority boost.
func sortSourcesByQuality(sources []model.AggregatedSource) {
	if len(sources) <= 1 {
		return
	}

	getQualityScore := func(s *model.AggregatedSource) int {
		remarks := strings.ToUpper(s.VodRemarks)
		score := 0
		if strings.Contains(remarks, "4K") || strings.Contains(remarks, "2160P") {
			score += 300
		} else if strings.Contains(remarks, "1080P") || strings.Contains(remarks, "HD") || strings.Contains(remarks, "超清") {
			score += 200
		} else if strings.Contains(remarks, "720P") || strings.Contains(remarks, "高清") {
			score += 100
		}
		if strings.Contains(remarks, "完结") || strings.Contains(remarks, "全集") {
			score += 150
		}
		return score
	}

	sort.SliceStable(sources, func(i, j int) bool {
		srcI := &sources[i]
		srcJ := &sources[j]

		hasLatencyI := srcI.LatencyMs > 0
		hasLatencyJ := srcJ.LatencyMs > 0

		if hasLatencyI && !hasLatencyJ {
			return true
		}
		if !hasLatencyI && hasLatencyJ {
			return false
		}

		if hasLatencyI && hasLatencyJ {
			// If latency difference is significant (> 400ms), lower latency wins
			diff := srcI.LatencyMs - srcJ.LatencyMs
			if diff > 400 {
				return false
			}
			if diff < -400 {
				return true
			}
			// If latencies are within 400ms of each other, check quality definition score
			scoreI := getQualityScore(srcI)
			scoreJ := getQualityScore(srcJ)
			if scoreI != scoreJ {
				return scoreI > scoreJ
			}
			return srcI.LatencyMs < srcJ.LatencyMs
		}

		// Both untested: sort by quality definition score
		scoreI := getQualityScore(srcI)
		scoreJ := getQualityScore(srcJ)
		if scoreI != scoreJ {
			return scoreI > scoreJ
		}
		return srcI.SourceName < srcJ.SourceName
	})
}

var (
	reBracketsContent = regexp.MustCompile(`(?i)[(（\[【{][^()（）\[\]【】{}]*(?:20\d\d|19\d\d|4k|1080p|720p|hd|bd|uhd|国语|粤语|中字|字幕|双语|蓝光|抢先|版|腾讯|爱奇艺|优酷|网飞|netflix|未删减)[^()（）\[\]【】{}]*[)）\]】}]`)
	reTags            = regexp.MustCompile(`(?i)(4k|1080p|720p|hd|bd|uhd|超清|高清|蓝光|原画|高码率|60帧|120帧|国语|粤语|中字|中文字幕|双语|原声|抢先版|tc版|ts版|未删减版|完整版|加长版|导演剪辑版|电视剧版|电影版|动画版|剧版|影版)`)
	reYear            = regexp.MustCompile(`\b(19\d\d|20\d\d)\b`)
	rePunct           = regexp.MustCompile(`[\s\p{P}\p{S}]+`)
	reHTMLTags        = regexp.MustCompile(`(?i)<[^>]*>`)

	reSeasonEn     = regexp.MustCompile(`(?i)\b(?:season|s)\s*0*([1-9]\d?)\b`)
	reSeasonCnWord = regexp.MustCompile(`第\s*([一二两三四五六七八九十\d]+)\s*[季部]`)
)
