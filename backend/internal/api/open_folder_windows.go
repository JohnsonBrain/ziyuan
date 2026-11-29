//go:build windows

package api

import (
	"fmt"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
)

func createOpenFolderCmd(targetPath string, isDir bool) *exec.Cmd {
	// Strip double quotes, newlines, and control characters to prevent breaking out of CmdLine parameter quoting
	cleanPath := filepath.Clean(targetPath)
	cleanPath = strings.ReplaceAll(cleanPath, `"`, "")
	cleanPath = strings.ReplaceAll(cleanPath, "\r", "")
	cleanPath = strings.ReplaceAll(cleanPath, "\n", "")
	cleanPath = strings.TrimSpace(cleanPath)

	cmd := exec.Command("explorer.exe")
	if isDir {
		cmd.SysProcAttr = &syscall.SysProcAttr{
			CmdLine: fmt.Sprintf(`explorer.exe "%s"`, cleanPath),
		}
	} else {
		cmd.SysProcAttr = &syscall.SysProcAttr{
			CmdLine: fmt.Sprintf(`explorer.exe /select,"%s"`, cleanPath),
		}
	}
	return cmd
}
