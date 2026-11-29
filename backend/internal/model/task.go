package model

import "time"

type TaskStatus string

const (
	StatusPending     TaskStatus = "pending"
	StatusDownloading TaskStatus = "downloading"
	StatusPaused      TaskStatus = "paused"
	StatusMerging     TaskStatus = "merging"
	StatusCompleted   TaskStatus = "completed"
	StatusFailed      TaskStatus = "failed"
)

// DownloadTask represents a video download task
type DownloadTask struct {
	ID                 string     `json:"id"`
	UserID             string     `json:"userId"`
	Username           string     `json:"username"`
	Title              string     `json:"title"`
	Episode            string     `json:"episode"`
	SourceName         string     `json:"sourceName"`
	SourceURL          string     `json:"sourceUrl"`
	FilePath           string     `json:"filePath"`
	RelativePath       string     `json:"relativePath"`
	TempDir            string     `json:"tempDir"`
	Status             TaskStatus `json:"status"`
	Priority           int        `json:"priority"`
	TotalSegments      int        `json:"totalSegments"`
	DownloadedSegments int        `json:"downloadedSegments"`
	TotalBytes         int64      `json:"totalBytes"`
	SpeedBytesSec      int64      `json:"speedBytesSec"`
	Progress           float64    `json:"progress"` // 0.0 - 100.0
	ErrorMsg           string     `json:"errorMsg"`
	AutoMergeBatchID   string     `json:"autoMergeBatchId,omitempty"`
	CreatedAt          time.Time  `json:"createdAt"`
	UpdatedAt          time.Time  `json:"updatedAt"`
}

// DownloadEvent represents event pushed through SSE
type DownloadEvent struct {
	TaskID             string     `json:"taskId"`
	UserID             string     `json:"userId,omitempty"`
	Title              string     `json:"title"`
	Episode            string     `json:"episode"`
	Status             TaskStatus `json:"status"`
	Progress           float64    `json:"progress"`
	SpeedFormatted     string     `json:"speedFormatted"`
	SpeedBytesSec      int64      `json:"speedBytesSec"`
	DownloadedSegments int        `json:"downloadedSegments"`
	TotalSegments      int        `json:"totalSegments"`
	TotalBytes         int64      `json:"totalBytes"`
	ErrorMsg           string     `json:"errorMsg,omitempty"`
}

// Settings represents global system configuration
type Settings struct {
	DownloadDir        string  `json:"downloadDir"`
	MaxConcurrentTasks int     `json:"maxConcurrentTasks"`
	MaxThreadsPerTask  int     `json:"maxThreadsPerTask"`
	EnableFFmpeg       bool    `json:"enableFFmpeg"`
	FFmpegPath         string  `json:"ffmpegPath"`
	AllowRegistration  bool    `json:"allowRegistration"`
	JWTSecret          string  `json:"jwtSecret"`
	MinFreeDiskGB      int     `json:"minFreeDiskGB"`
	MaxDownloadSpeedMB float64 `json:"maxDownloadSpeedMB"` // 0 = unlimited, e.g. 5.0 = 5 MB/s
}
