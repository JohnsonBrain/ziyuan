package model

import "time"

type WatchHistory struct {
	ID              string    `json:"id"`
	UserID          string    `json:"userId"`
	VideoTitle      string    `json:"videoTitle"`
	EpisodeName     string    `json:"episodeName"`
	SourceName      string    `json:"sourceName"`
	ProgressSeconds float64   `json:"progressSeconds"`
	DurationSeconds float64   `json:"durationSeconds"`
	Poster          string    `json:"poster"`
	UpdatedAt       time.Time `json:"updatedAt"`
}
