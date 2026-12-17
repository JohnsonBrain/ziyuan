package storage

import (
	"testing"
)

func TestExtractEpisodeNumberChinese(t *testing.T) {
	cases := []struct {
		input    string
		expected int
	}{
		{"第一集", 1},
		{"第01集", 1},
		{"第1集", 1},
		{"第十集", 10},
		{"第十一集", 11},
		{"第二十集", 20},
		{"第二十五集", 25},
		{"第九十九集", 99},
		{"第一百集", 100},
		{"第一百零五集", 105},
		{"两百一十集", 210},
		{"第三话", 3},
		{"第十二期", 12},
		{"五回", 5},
		{"1080P 第5集", 5},
		{"360", 360},
		{"1080P", -1},
		{"2024 360集", 360},
		{"2024年第一期", 1},
		{"2024-05-01 第一集", 1},
		{"2024 第一期", 1},
		{"2024 第2期", 2},
	}

	for _, c := range cases {
		got := extractEpisodeNumber(c.input)
		if got != c.expected {
			t.Errorf("extractEpisodeNumber(%q) = %d; want %d", c.input, got, c.expected)
		}
	}
}
