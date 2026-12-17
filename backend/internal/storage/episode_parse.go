package storage

import (
	"regexp"
	"strconv"
	"strings"
)

var (
	epRegexPrefixed = regexp.MustCompile(`(?i)(?:第|ep|e)\s*(\d+)`)
	epRegexSuffixed = regexp.MustCompile(`(\d+)\s*(?:集|话|期|回)`)
	epRegexGeneral  = regexp.MustCompile(`(\d+)`)
	resolutionRegex = regexp.MustCompile(`(?i)(?:1080|720|2160|480|360|4k|2k)[pP]?`)
	epRegexChinese  = regexp.MustCompile(`(?i)(?:第\s*([零一二两三四五六七八九十百千]+)(?:\s*(?:集|话|期|回))?|([零一二两三四五六七八九十百千]+)\s*(?:集|话|期|回))`)
)

func parseChineseNumber(s string) int {
	if s == "" {
		return -1
	}
	chineseDigits := map[rune]int{
		'零': 0, '一': 1, '二': 2, '两': 2, '三': 3, '四': 4,
		'五': 5, '六': 6, '七': 7, '八': 8, '九': 9,
	}

	total := 0
	curr := 0
	hasUnit := false

	for _, r := range s {
		if d, ok := chineseDigits[r]; ok {
			curr = d
		} else if r == '十' {
			hasUnit = true
			if curr == 0 {
				curr = 1
			}
			total += curr * 10
			curr = 0
		} else if r == '百' {
			hasUnit = true
			total += curr * 100
			curr = 0
		} else if r == '千' {
			hasUnit = true
			total += curr * 1000
			curr = 0
		} else {
			return -1
		}
	}
	total += curr
	if total == 0 && !hasUnit && s != "零" {
		return -1
	}
	return total
}

func extractEpisodeNumber(ep string) int {
	for _, pattern := range []*regexp.Regexp{epRegexPrefixed, epRegexSuffixed} {
		if match := pattern.FindStringSubmatch(ep); len(match) > 1 {
			if number, err := strconv.Atoi(match[1]); err == nil {
				return number
			}
		}
	}
	if number, err := strconv.Atoi(strings.TrimSpace(ep)); err == nil && number >= 0 {
		return number
	}
	if m := epRegexChinese.FindStringSubmatch(ep); len(m) > 0 {
		cnStr := m[1]
		if cnStr == "" && len(m) > 2 {
			cnStr = m[2]
		}
		if val := parseChineseNumber(cnStr); val >= 0 {
			return val
		}
	}
	clean := resolutionRegex.ReplaceAllString(ep, "")
	if m := epRegexGeneral.FindStringSubmatch(clean); len(m) > 1 {
		if val, err := strconv.Atoi(m[1]); err == nil {
			return val
		}
	}
	return -1
}

func escapeSQLLike(s string) string {
	s = strings.ReplaceAll(s, `\`, `\\`)
	s = strings.ReplaceAll(s, `%`, `\%`)
	s = strings.ReplaceAll(s, `_`, `\_`)
	return s
}
