//go:build windows

package util

import (
	"os"
	"path/filepath"
	"testing"
)

func TestFirstExistingFile(t *testing.T) {
	dir := t.TempDir()
	edge := filepath.Join(dir, "msedge.exe")
	if err := os.WriteFile(edge, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	missing := filepath.Join(dir, "missing.exe")

	tests := []struct {
		name  string
		paths []string
		want  string
		ok    bool
	}{
		{"none", nil, "", false},
		{"finds existing", []string{missing, edge}, edge, true},
		{"first existing wins", []string{edge, edge}, edge, true},
		{"skips directories", []string{dir}, "", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, ok := firstExistingFile(tt.paths)
			if got != tt.want || ok != tt.ok {
				t.Fatalf("firstExistingFile() = %q, %v; want %q, %v", got, ok, tt.want, tt.ok)
			}
		})
	}
}
