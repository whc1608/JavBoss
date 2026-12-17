//go:build !windows

package util

func openURLInBrowser(rawURL string) (bool, error) {
	return false, nil
}
