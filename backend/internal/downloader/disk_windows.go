//go:build windows

package downloader

import (
	"fmt"
	"path/filepath"
	"syscall"
	"unsafe"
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

var (
	kernel32            = syscall.NewLazyDLL("kernel32.dll")
	getDiskFreeSpaceExW = kernel32.NewProc("GetDiskFreeSpaceExW")
)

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
	absPath, err := filepath.Abs(path)
	if err != nil {
		absPath = path
	}
	vol := filepath.VolumeName(absPath)
	if vol != "" {
		vol += `\`
	} else {
		vol = absPath
	}

	utfPtr, err := syscall.UTF16PtrFromString(vol)
	if err != nil {
		return nil, err
	}

	var freeBytesAvailable, totalNumberOfBytes, totalNumberOfFreeBytes uint64

	r1, _, errSys := getDiskFreeSpaceExW.Call(
		uintptr(unsafe.Pointer(utfPtr)),
		uintptr(unsafe.Pointer(&freeBytesAvailable)),
		uintptr(unsafe.Pointer(&totalNumberOfBytes)),
		uintptr(unsafe.Pointer(&totalNumberOfFreeBytes)),
	)
	if r1 == 0 {
		return nil, errSys
	}

	used := uint64(0)
	if totalNumberOfBytes >= freeBytesAvailable {
		used = totalNumberOfBytes - freeBytesAvailable
	}
	percent := 0.0
	if totalNumberOfBytes > 0 {
		percent = float64(used) / float64(totalNumberOfBytes) * 100.0
	}

	return &DiskSpaceInfo{
		TotalBytes:      totalNumberOfBytes,
		FreeBytes:       totalNumberOfFreeBytes,
		AvailableBytes:  freeBytesAvailable,
		UsedBytes:       used,
		UsagePercent:    percent,
		TotalFormat:     formatDiskBytes(totalNumberOfBytes),
		AvailableFormat: formatDiskBytes(freeBytesAvailable),
	}, nil
}
