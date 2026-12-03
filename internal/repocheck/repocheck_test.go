package repocheck

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// root is the top of the checkout: this package is internal/repocheck.
const root = "../.."

// tracked returns the tracked files under root that match the pathspecs
// and are on disk, as paths relative to root. The test cache cannot see a
// new tracked file, so mise run docs:check runs these tests with -count=1.
func tracked(t *testing.T, pathspecs ...string) []string {
	t.Helper()
	out, err := exec.Command("git", append([]string{"-C", root, "ls-files", "-z", "--"}, pathspecs...)...).Output()
	if err != nil {
		t.Fatalf("git ls-files: %v", err)
	}
	var files []string
	for _, f := range strings.Split(strings.TrimRight(string(out), "\x00"), "\x00") {
		if _, err := os.Stat(filepath.Join(root, f)); f != "" && err == nil {
			files = append(files, f)
		}
	}
	if len(files) == 0 {
		t.Fatalf("git ls-files %v lists no file", pathspecs)
	}
	return files
}

// read returns the file at path relative to root, and whether it is text:
// a file with a NUL byte is not.
func read(t *testing.T, path string) (string, bool) {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(root, path))
	if err != nil {
		t.Fatal(err)
	}
	return string(b), !bytes.Contains(b, []byte{0})
}
