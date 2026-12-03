package repocheck

import (
	"fmt"
	"path"
	"regexp"
	"strings"
	"testing"
	"unicode"
)

var (
	mdLink     = regexp.MustCompile(`\]\(([^)\s]+)\)`)
	inlineCode = regexp.MustCompile("`([^`]+)`")
	miseRun    = regexp.MustCompile(`\bmise run ([A-Za-z](?:[A-Za-z0-9:_.-]*[A-Za-z0-9_-])?)`)
	miseTask   = regexp.MustCompile(`(?m)^\[tasks\.(?:"([^"]+)"|([A-Za-z0-9_-]+))\]`)
	heading    = regexp.MustCompile(`^#{1,6} +(.+?) *#*$`)
	// repoPath is a backticked path that the docs check: the other
	// backticked tokens, such as Go import paths and pass entries, give
	// false hits.
	repoPath = regexp.MustCompile(`^(?:cmd|internal|docs|examples|scripts|\.github)/[^\s*<>{}$#:]*$`)
)

// TestDocs fails on a relative link or #anchor in a tracked Markdown file
// that resolves to no tracked file or heading, a mise run of a task that
// .mise.toml lacks, and a backticked repository path that does not exist.
// CHANGELOG.md is history, and is not read.
func TestDocs(t *testing.T) {
	files := tracked(t, ".")
	exists := map[string]bool{}
	for _, f := range files {
		exists[f] = true
		for d := path.Dir(f); d != "."; d = path.Dir(d) {
			exists[d] = true
		}
	}
	tasks := miseTasks(t)
	anchors := map[string]map[string]bool{}
	anchorsOf := func(file string) map[string]bool {
		if anchors[file] == nil {
			text, _ := read(t, file)
			anchors[file] = headingAnchors(text)
		}
		return anchors[file]
	}
	for _, file := range tracked(t, "*.md", ":!CHANGELOG.md") {
		text, _ := read(t, file)
		fence := false
		for i, line := range strings.Split(text, "\n") {
			bad := func(target, section string) {
				t.Errorf("%s:%d: %s; see docs/DOCUMENTING.md, %q", file, i+1, target, section)
			}
			for _, m := range miseRun.FindAllStringSubmatch(line, -1) {
				if !tasks[m[1]] {
					bad(fmt.Sprintf("mise task %q is not in .mise.toml", m[1]), "Language and citation")
				}
			}
			if strings.HasPrefix(strings.TrimSpace(line), "```") {
				fence = !fence
			}
			if fence {
				continue
			}
			for _, m := range inlineCode.FindAllStringSubmatch(line, -1) {
				p := strings.TrimRight(m[1], "/")
				if repoPath.MatchString(m[1]) && !strings.HasSuffix(m[1], "/...") && !exists[p] {
					bad(fmt.Sprintf("path %s does not exist", m[1]), "Before you land a doc change")
				}
			}
			for _, m := range mdLink.FindAllStringSubmatch(inlineCode.ReplaceAllString(line, ""), -1) {
				target := m[1]
				if strings.Contains(target, ":") {
					continue
				}
				ref, anchor, _ := strings.Cut(target, "#")
				dest := file
				if ref != "" {
					dest = path.Clean(path.Join(path.Dir(file), strings.TrimRight(ref, "/")))
					if !exists[dest] {
						bad(fmt.Sprintf("link %s resolves to no tracked file", target), "Before you land a doc change")
						continue
					}
				}
				if anchor != "" && strings.HasSuffix(dest, ".md") && !anchorsOf(dest)[anchor] {
					bad(fmt.Sprintf("link %s names no heading of %s", target, dest), "Before you land a doc change")
				}
			}
		}
	}
}

func miseTasks(t *testing.T) map[string]bool {
	t.Helper()
	text, _ := read(t, ".mise.toml")
	tasks := map[string]bool{}
	for _, m := range miseTask.FindAllStringSubmatch(text, -1) {
		tasks[m[1]+m[2]] = true
	}
	return tasks
}

// headingAnchors are the anchors GitHub gives the headings of a Markdown
// text: lower case, punctuation and symbols dropped (letters, numbers and
// marks stay), spaces as hyphens, and -1, -2 on a repeat.
func headingAnchors(text string) map[string]bool {
	anchors := map[string]bool{}
	seen := map[string]int{}
	fence := false
	for _, line := range strings.Split(text, "\n") {
		if strings.HasPrefix(strings.TrimSpace(line), "```") {
			fence = !fence
		}
		m := heading.FindStringSubmatch(line)
		if fence || m == nil {
			continue
		}
		var b strings.Builder
		for _, r := range strings.ToLower(m[1]) {
			switch {
			case r == ' ':
				b.WriteRune('-')
			case r == '-' || r == '_' || unicode.IsLetter(r) || unicode.IsNumber(r) || unicode.IsMark(r):
				b.WriteRune(r)
			}
		}
		a := b.String()
		if n := seen[a]; n > 0 {
			anchors[fmt.Sprintf("%s-%d", a, n)] = true
		} else {
			anchors[a] = true
		}
		seen[a]++
	}
	return anchors
}
