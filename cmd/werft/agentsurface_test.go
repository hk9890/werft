package main

import (
	"bytes"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"reflect"
	"strings"
	"testing"

	"github.com/hk9890/werft/internal/lease"
)

var update = flag.Bool("update", false, "write testdata/agent-surface.golden from the code")

// agentCommands are the commands the hook of the werft plugin lets an agent
// run.
var agentCommands = []string{"images", "lease", "leases", "extend", "release", "reap", "guide", "help"}

const agentSurfaceGolden = "testdata/agent-surface.golden"

// TestAgentSurface pins what the hook of the werft plugin copies: the agent
// commands and their flags, the id, owner and ssh_config fields of a lease,
// and the agent command sentence and the ssh, scp and tar forms of
// guide.txt. A change here needs a release
// of the plugin.
func TestAgentSurface(t *testing.T) {
	got := agentSurface(t)
	if *update {
		if err := os.WriteFile(agentSurfaceGolden, []byte(got), 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	want, err := os.ReadFile(agentSurfaceGolden)
	if err != nil {
		t.Fatal(err)
	}
	if got != string(want) {
		t.Errorf("the agent command surface changed: the werft plugin hook in claude-dev-tools (hooks/agent-commands.ts) copies this surface, so release the plugin with the change, then run: go test ./cmd/werft -run AgentSurface -update\n--- %s\n%s\n--- code\n%s", agentSurfaceGolden, want, got)
	}
}

func agentSurface(t *testing.T) string {
	t.Helper()
	var b strings.Builder
	b.WriteString("# The agent command surface that the hook of the werft plugin copies.\n")
	b.WriteString("# A change needs a release of the plugin: its hooks/agent-commands.ts copies this.\n")
	for _, name := range agentCommands {
		var out bytes.Buffer
		c := &cli{stdin: strings.NewReader(""), stdout: &out, stderr: io.Discard}
		if code := c.run([]string{"--json", name, "-h"}); code != 0 {
			t.Fatalf("werft --json %s -h exited %d", name, code)
		}
		var help commandJSON
		if err := json.Unmarshal(out.Bytes(), &help); err != nil {
			t.Fatalf("werft --json %s -h: %v", name, err)
		}
		fmt.Fprintf(&b, "command %s", name)
		for _, f := range help.Flags {
			dash := "--"
			if len(f.Name) == 1 {
				dash = "-"
			}
			fmt.Fprintf(&b, " %s%s", dash, f.Name)
		}
		b.WriteString("\n")
	}
	lt := reflect.TypeFor[lease.Lease]()
	for _, field := range []string{"ID", "Owner", "SSHConfig"} {
		f, ok := lt.FieldByName(field)
		if !ok {
			t.Fatalf("lease.Lease has no field %s", field)
		}
		fmt.Fprintf(&b, "lease field %s\n", f.Tag.Get("json"))
	}
	guide, err := os.ReadFile("guide.txt")
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(string(guide), "\n")
	for i, line := range lines {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "- Use only werft ") {
			sentence := []string{line}
			for _, next := range lines[i+1:] {
				if next = strings.TrimSpace(next); next == "" || strings.HasPrefix(next, "- ") {
					break
				}
				sentence = append(sentence, next)
			}
			fmt.Fprintf(&b, "guide commands %s\n", strings.Join(sentence, " "))
		}
		if strings.Contains(line, "ssh -F") || strings.Contains(line, "scp -F") || strings.HasPrefix(line, "tar ") {
			fmt.Fprintf(&b, "guide %s\n", line)
		}
	}
	return b.String()
}
