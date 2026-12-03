package repocheck

import (
	"regexp"
	"slices"
	"strings"
	"testing"
)

// The forms of a value from the owner's own setup, each with the one value
// it holds in group 1. Only stand-ins are allowed, so the test names no real
// value.
var (
	homeDir   = regexp.MustCompile(`/home/([A-Za-z0-9_.$-]+)(?:/|\b)`)
	mediaDir  = regexp.MustCompile(`/media/([A-Za-z0-9_.$-]+)/`)
	userKey   = regexp.MustCompile(`\b(?:user|username|User)\s*[=:]\s*"([^"]*)"`)
	githubURL = regexp.MustCompile(`github\.com/([A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+)`)
	// goTool is a Go tool that .mise.toml installs: a published module.
	goTool = regexp.MustCompile(`"go:github\.com/([A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+)`)
)

var (
	genericLogins = []string{"tester", "u"}
	genericUsers  = []string{"tester", "u", "root"}
	// ownRepos are werft and the published repositories its docs link to.
	ownRepos = []string{"hk9890/werft", "hk9890/claude-dev-tools"}
)

// TestGenericValues fails on a login, a mount path, a user or a GitHub
// repository in a tracked file that is not a stand-in or a published
// repository: the repository is public.
func TestGenericValues(t *testing.T) {
	published := publishedRepos(t)
	for _, path := range tracked(t, ".") {
		text, ok := read(t, path)
		if !ok {
			continue
		}
		for i, line := range strings.Split(text, "\n") {
			bad := func(value string) {
				t.Errorf("%s:%d: %q is not a generic value; see docs/CODING.md#where-code-goes, \"Generic values\"", path, i+1, value)
			}
			for _, m := range homeDir.FindAllStringSubmatch(line, -1) {
				if !slices.Contains(genericLogins, m[1]) && !strings.HasPrefix(m[1], "$") {
					bad(m[0])
				}
			}
			for _, m := range mediaDir.FindAllStringSubmatch(line, -1) {
				if m[1] != "tester" && !strings.HasPrefix(m[1], "$") {
					bad(m[0])
				}
			}
			for _, m := range userKey.FindAllStringSubmatch(line, -1) {
				if !slices.Contains(genericUsers, m[1]) && !strings.HasPrefix(m[1], "<") {
					bad(m[0])
				}
			}
			for _, m := range githubURL.FindAllStringSubmatch(line, -1) {
				repo := strings.TrimSuffix(m[1], ".git")
				if !strings.HasPrefix(repo, "example/") && !slices.Contains(ownRepos, repo) && !published[repo] {
					bad(m[0])
				}
			}
		}
	}
}

// publishedRepos are the GitHub repositories of the modules in go.mod and
// go.sum and of the Go tools in .mise.toml.
func publishedRepos(t *testing.T) map[string]bool {
	t.Helper()
	repos := map[string]bool{}
	for _, f := range []string{"go.mod", "go.sum"} {
		text, _ := read(t, f)
		for _, m := range githubURL.FindAllStringSubmatch(text, -1) {
			repos[m[1]] = true
		}
	}
	text, _ := read(t, ".mise.toml")
	for _, m := range goTool.FindAllStringSubmatch(text, -1) {
		repos[m[1]] = true
	}
	return repos
}
