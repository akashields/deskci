//go:build !windows

package server

import (
	"fmt"
	"os/exec"
	"runtime"
	"strings"
)

func pickFolderNative(initialDir, title string) (string, bool, error) {
	if runtime.GOOS == "darwin" {
		script := `POSIX path of (choose folder with prompt "` + strings.ReplaceAll(title, `"`, `\"`) + `")`
		out, err := exec.Command("osascript", "-e", script).Output()
		if err != nil {
			return "", true, nil
		}
		p := strings.TrimSpace(string(out))
		return p, p == "", nil
	}
	if z, err := exec.LookPath("zenity"); err == nil {
		args := []string{"--file-selection", "--directory"}
		if title != "" {
			args = append(args, "--title="+title)
		}
		if initialDir != "" {
			args = append(args, "--filename="+strings.TrimRight(initialDir, "/")+"/")
		}
		out, err := exec.Command(z, args...).Output()
		if err != nil {
			return "", true, nil
		}
		p := strings.TrimSpace(string(out))
		return p, p == "", nil
	}
	return "", false, fmt.Errorf("native folder picker unavailable (install zenity or type the path manually)")
}

func pickFileNative(initialDir, title, filter string) (string, bool, error) {
	if runtime.GOOS == "darwin" {
		script := `POSIX path of (choose file with prompt "` + strings.ReplaceAll(title, `"`, `\"`) + `")`
		out, err := exec.Command("osascript", "-e", script).Output()
		if err != nil {
			return "", true, nil
		}
		p := strings.TrimSpace(string(out))
		return p, p == "", nil
	}
	if z, err := exec.LookPath("zenity"); err == nil {
		args := []string{"--file-selection"}
		if title != "" {
			args = append(args, "--title="+title)
		}
		if initialDir != "" {
			args = append(args, "--filename="+strings.TrimRight(initialDir, "/")+"/")
		}
		out, err := exec.Command(z, args...).Output()
		if err != nil {
			return "", true, nil
		}
		p := strings.TrimSpace(string(out))
		return p, p == "", nil
	}
	return "", false, fmt.Errorf("native file picker unavailable (install zenity or type the path manually)")
}
