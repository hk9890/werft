package state_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/hk9890/werft/internal/state"
)

func TestWriteAtomicReplacesTheWholeFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "images.toml")
	for _, content := range []string{"a long first content", "short"} {
		if err := state.WriteAtomic(path, []byte(content)); err != nil {
			t.Fatal(err)
		}
		if got, err := os.ReadFile(path); err != nil || string(got) != content {
			t.Errorf("content = %q, %v, want %q", got, err, content)
		}
	}
	if entries, _ := os.ReadDir(dir); len(entries) != 1 {
		t.Errorf("%d files are left, want the file alone", len(entries))
	}
}
