//go:build !windows

package downloader

import (
	"fmt"
	"syscall"
)

type DiskSpaceInfo struct {
	TotalBytes      uint64  `json:"totalBytes"`
	FreeBytes       uint64  `json:"freeBytes"`
	AvailableBytes  uint64  `json:"availableBytes"`
	UsedBytes       uint64  `json:"usedBytes"`
	UsagePercent    float64 `json:"usagePercent"`
	TotalFormat     string  `json:"totalFormat"`
	AvailableFormat string  `json:"availableFormat"`
}

func formatDiskBytes(b uint64) string {
	const unit = 1024
	if b < unit {
		return fmt.Sprintf("%d B", b)
	}
	f := float64(b)
	if f >= unit*unit*unit*unit {
		return fmt.Sprintf("%.2f TB", f/(unit*unit*unit*unit))
	}
	if f >= unit*unit*unit {
		return fmt.Sprintf("%.2f GB", f/(unit*unit*unit))
	}
	if f >= unit*unit {
		return fmt.Sprintf("%.1f MB", f/(unit*unit))
	}
	return fmt.Sprintf("%.1f KB", f/unit)
}

func GetDiskSpace(path string) (*DiskSpaceInfo, error) {
	var stat syscall.Statfs_t
	if err := syscall.Statfs(path, &stat); err != nil {
		return nil, err
	}

	total := stat.Blocks * uint64(stat.Bsize)
	free := stat.Bfree * uint64(stat.Bsize)
	avail := stat.Bavail * uint64(stat.Bsize)
	used := uint64(0)
	if total >= avail {
		used = total - avail
	}
	percent := 0.0
	if total > 0 {
		percent = float64(used) / float64(total) * 100.0
	}

	return &DiskSpaceInfo{
		TotalBytes:      total,
		FreeBytes:       free,
		AvailableBytes:  avail,
		UsedBytes:       used,
		UsagePercent:    percent,
		TotalFormat:     formatDiskBytes(total),
		AvailableFormat: formatDiskBytes(avail),
	}, nil
}
