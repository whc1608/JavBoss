//go:build !windows

package javlibrary

// activateBrowserWindow is a no-op outside Windows; the DevTools prompt there
// is raised by the browser itself.
func activateBrowserWindow() bool { return false }
