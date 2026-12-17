//go:build windows

package util

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

const edgeAppPathKey = `SOFTWARE\Microsoft\Windows\CurrentVersion\App Paths\msedge.exe`

// openURLInBrowser opens rawURL in Microsoft Edge when it can be located. The
// bool reports whether this function handled the request; false means the
// caller should fall back to the system default browser.
func openURLInBrowser(rawURL string) (bool, error) {
	edge, ok := findMicrosoftEdge()
	if !ok {
		return false, nil
	}
	cmd := exec.Command(edge, rawURL)
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: windows.CREATE_NO_WINDOW}
	if err := startCommand(cmd, "open url in edge"); err != nil {
		return true, err
	}
	return true, nil
}

func findMicrosoftEdge() (string, bool) {
	candidates := make([]string, 0, 6)
	for _, root := range []registry.Key{registry.CURRENT_USER, registry.LOCAL_MACHINE} {
		key, err := registry.OpenKey(root, edgeAppPathKey, registry.QUERY_VALUE)
		if err != nil {
			continue
		}
		if value, _, err := key.GetStringValue(""); err == nil && value != "" {
			candidates = append(candidates, strings.Trim(value, `"`))
		}
		key.Close()
	}
	candidates = append(candidates, edgeInstallPaths()...)
	return firstExistingFile(candidates)
}

func edgeInstallPaths() []string {
	paths := []string{
		`C:\Program Files (x86)\Microsoft\Edge\Application\msedge.exe`,
		`C:\Program Files\Microsoft\Edge\Application\msedge.exe`,
	}
	if local := os.Getenv("LOCALAPPDATA"); local != "" {
		paths = append(paths, filepath.Join(local, "Microsoft", "Edge", "Application", "msedge.exe"))
	}
	return paths
}

func firstExistingFile(paths []string) (string, bool) {
	for _, p := range paths {
		if info, err := os.Stat(p); err == nil && !info.IsDir() {
			return p, true
		}
	}
	return "", false
}
