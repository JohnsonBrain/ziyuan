package model

import "time"

type UserRole string

const (
	RoleAdmin UserRole = "admin"
	RoleUser  UserRole = "user"
)

// User represents a registered system user
type User struct {
	ID           string    `json:"id"`
	Username     string    `json:"username"`
	PasswordHash string    `json:"-"`
	Role         UserRole  `json:"role"`
	Status       int       `json:"status"` // 1: enabled, 0: disabled
	TokenVersion int       `json:"-"`      // bumped on password change/reset to revoke old JWTs
	CreatedAt    time.Time `json:"createdAt"`
	UpdatedAt    time.Time `json:"updatedAt"`
}

// JWTClaims holds authenticated user token claims
type JWTClaims struct {
	UserID   string   `json:"uid"`
	Username string   `json:"name"`
	Role     UserRole `json:"role"`
	Exp      int64    `json:"exp"`
	Ver      int      `json:"ver,omitempty"`
}

// SourceStats reflects the last recorded checks of currently enabled sources.
type SourceStats struct {
	TotalSources     int   `json:"totalSources"`
	EnabledSources   int   `json:"enabledSources"`
	CheckedSources   int   `json:"checkedSources"`
	OnlineSources    int   `json:"onlineSources"`
	AverageLatencyMs int64 `json:"averageLatencyMs"`
}

// AdminStats provides dashboard metrics for the management console
type AdminStats struct {
	TotalUsers  int `json:"totalUsers"`
	ActiveUsers int `json:"activeUsers"`
	SourceStats
	TotalTasks        int     `json:"totalTasks"`
	ActiveTasks       int     `json:"activeTasks"`
	CompletedTasks    int     `json:"completedTasks"`
	TotalStorageBytes int64   `json:"totalStorageBytes"`
	UptimeSeconds     int64   `json:"uptimeSeconds"`
	Goroutines        int     `json:"goroutines"`
	MemoryAllocMB     float64 `json:"memoryAllocMb"`
}
