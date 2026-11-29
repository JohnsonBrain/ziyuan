package model

// CMSResponse represents standard MacCMS v10 JSON API response
type CMSResponse struct {
	Code      any           `json:"code"`
	Msg       string        `json:"msg"`
	Page      any           `json:"page"`
	PageCount any           `json:"pagecount"`
	Limit     any           `json:"limit"`
	Total     any           `json:"total"`
	List      []CMSVodItem  `json:"list"`
	Class     []CMSCategory `json:"class"`
}

// CMSVodItem represents a single video record returned by MacCMS v10
type CMSVodItem struct {
	VodID       any    `json:"vod_id"`
	VodName     string `json:"vod_name"`
	TypeID      any    `json:"type_id"`
	TypeName    string `json:"type_name"`
	VodPic      string `json:"vod_pic"`
	VodActor    string `json:"vod_actor"`
	VodDirector string `json:"vod_director"`
	VodRemarks  string `json:"vod_remarks"`
	VodPubdate  string `json:"vod_pubdate"`
	VodArea     string `json:"vod_area"`
	VodLang     string `json:"vod_lang"`
	VodYear     string `json:"vod_year"`
	VodTime     string `json:"vod_time"`
	VodContent  string `json:"vod_content"`
	VodPlayFrom string `json:"vod_play_from"` // e.g. "ffm3u8$$$lzm3u8"
	VodPlayURL  string `json:"vod_play_url"`  // e.g. "第01集$http://...#第02集$http://...$$$第01集$..."
	VodDownFrom string `json:"vod_down_from"`
	VodDownURL  string `json:"vod_down_url"`
}

// CMSCategory represents category in MacCMS
type CMSCategory struct {
	TypeID   any    `json:"type_id"`
	TypeName string `json:"type_name"`
}

// Episode represents a single episode or stream link
type Episode struct {
	Name string `json:"name"` // e.g. "第01集", "HD高清"
	URL  string `json:"url"`  // e.g. "https://.../index.m3u8"
}

// Playlist represents one play line/source (e.g. "专线1", "优质源")
type Playlist struct {
	From       string    `json:"from"`
	PlayerName string    `json:"playerName"`
	Episodes   []Episode `json:"episodes"`
}

// AggregatedVideo represents unified deduplicated video record
type AggregatedVideo struct {
	Title     string              `json:"title"`
	TypeName  string              `json:"typeName"`
	Year      string              `json:"year"`
	Area      string              `json:"area"`
	Poster    string              `json:"poster"`
	Remarks   string              `json:"remarks"`
	Actor     string              `json:"actor"`
	Director  string              `json:"director"`
	Content   string              `json:"content"`
	Sources   []AggregatedSource  `json:"sources"`
}

// AggregatedSource represents one source providing this video
type AggregatedSource struct {
	SourceID   string `json:"sourceId"`
	SourceName string `json:"sourceName"`
	VodID      any    `json:"vodId"`
	VodRemarks string `json:"vodRemarks"`
	VodTime    string `json:"vodTime"`
	LatencyMs  int64  `json:"latencyMs,omitempty"`
}

// VideoDetail represents complete detailed video info with parsed playlists
type VideoDetail struct {
	SourceID   string     `json:"sourceId"`
	SourceName string     `json:"sourceName"`
	VodID      any        `json:"vodId"`
	VodName    string     `json:"vodName"`
	TypeName   string     `json:"typeName"`
	VodPic     string     `json:"vodPic"`
	VodActor   string     `json:"vodActor"`
	VodRemarks string     `json:"vodRemarks"`
	VodYear    string     `json:"vodYear"`
	VodArea    string     `json:"vodArea"`
	VodContent string     `json:"vodContent"`
	Playlists  []Playlist `json:"playlists"`
}
