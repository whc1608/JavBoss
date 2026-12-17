//go:build !windows

package javlibrary

import "os/exec"

// setDetachedProcess is a no-op outside Windows.
func setDetachedProcess(cmd *exec.Cmd) {}
