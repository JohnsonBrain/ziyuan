//go:build !windows

package api

import (
	"os/exec"
	"path/filepath"
	"runtime"
)

func createOpenFolderCmd(targetPath string, isDir bool) *exec.Cmd {
	switch runtime.GOOS {
	case "darwin":
		if isDir {
			return exec.Command("open", targetPath)
		}
		return exec.Command("open", "-R", targetPath)
	case "linux":
		dir := targetPath
		if !isDir {
			dir = filepath.Dir(targetPath)
		}
		return exec.Command("xdg-open", dir)
	default:
		dir := targetPath
		if !isDir {
			dir = filepath.Dir(targetPath)
		}
		return exec.Command("xdg-open", dir)
	}
}
