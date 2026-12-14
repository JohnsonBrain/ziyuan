package model

import "time"

// Source represents a CMS resource site configuration
type Source struct {
	ID             string    `json:"id"`
	Name           string    `json:"name"`
	API            string    `json:"api"`
	APIType        string    `json:"apiType"`
	Uptime         string    `json:"uptime"`
	Speed          string    `json:"speed"`
	TotalResources int       `json:"totalResources"`
	Categories     []string  `json:"categories"`
	Enabled        bool      `json:"enabled"`
	LatencyMs      int64     `json:"latencyMs"` // -1 means untested or timeout
	LastCheckAt    time.Time `json:"lastCheckAt,omitzero"`
}

// RawSource matches the JSON structure in ziyuanzu-cms-interfaces.json
type RawSource struct {
	Name           string   `json:"name"`
	API            string   `json:"api"`
	APIType        string   `json:"apiType"`
	Uptime         string   `json:"uptime"`
	Speed          string   `json:"speed"`
	TotalResources int      `json:"totalResources"`
	Categories     []string `json:"categories"`
}
