package main

import (
	"bytes"
	"encoding/json"
	"flag"
	"os"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/hk9890/werft/internal/failure"
)

type result struct {
	code   int
	stdout string
	stderr string
}

func runCLI(stdin string, tty bool, args ...string) result {
	var out, errOut bytes.Buffer
	c := &cli{stdin: strings.NewReader(stdin), stdout: &out, stderr: &errOut, tty: tty}
	code := c.run(args)
	return result{code: code, stdout: out.String(), stderr: errOut.String()}
}

func TestExitCodeTable(t *testing.T) {
	want := map[failure.Kind]int{
		failure.Failed: 1, failure.Usage: 2, failure.NotFound: 3, failure.Conflict: 4,
		failure.NeedsConfirmation: 5, failure.NoCapacity: 6, failure.Timeout: 7,
		failure.ChecksFailed: 8, failure.Unsupported: 9, failure.SecretUnavailable: 10,
	}
	for kind, code := range want {
		if got := exitCode(failure.New(kind, "x")); got != code {
			t.Errorf("exit code of %s = %d, want %d", kind, got, code)
		}
	}
	if exitCode(nil) != 0 || exitCode(bytes.ErrTooLarge) != 1 {
		t.Error("nil must exit 0 and a kindless error 1")
	}
}

func TestVersion(t *testing.T) {
	r := runCLI("", false, "version")
	if r.code != 0 || r.stdout != "werft dev (unknown, unknown)\n" {
		t.Errorf("version = %+v", r)
	}
	r = runCLI("", false, "version", "--json")
	var v map[string]string
	if err := json.Unmarshal([]byte(r.stdout), &v); err != nil || v["version"] != "dev" {
		t.Errorf("version --json = %q, %v", r.stdout, err)
	}
}

func TestUsageErrors(t *testing.T) {
	for _, args := range [][]string{{"bogus"}, {"version", "--bogus"}, {"version", "extra"}, {"help", "bogus"}} {
		r := runCLI("", false, args...)
		if r.code != 2 || !strings.HasPrefix(r.stderr, "werft: ") || r.stdout != "" {
			t.Errorf("%q = %+v, want exit 2 and a message on stderr", args, r)
		}
	}
}

func TestJSONError(t *testing.T) {
	r := runCLI("", false, "--json", "bogus")
	var doc struct {
		Error struct{ Kind, Message string }
	}
	if err := json.Unmarshal([]byte(r.stdout), &doc); err != nil {
		t.Fatalf("stdout is no JSON: %q", r.stdout)
	}
	if r.code != 2 || doc.Error.Kind != "usage" || !strings.Contains(doc.Error.Message, "bogus") || r.stderr != "" {
		t.Errorf("--json bogus = %+v", r)
	}
}

func TestJSONFlagStopsAtDoubleDash(t *testing.T) {
	c := &cli{}
	rest := c.globalFlags([]string{"version", "--", "--json"})
	if c.json || len(rest) != 3 {
		t.Errorf("globalFlags took --json after --: json=%v rest=%q", c.json, rest)
	}
}

func TestHelp(t *testing.T) {
	for _, args := range [][]string{{}, {"help"}, {"--help"}, {"-h"}} {
		r := runCLI("", false, args...)
		if r.code != 0 || !strings.Contains(r.stdout, "  version ") || !strings.Contains(r.stdout, "5   needs_confirmation") {
			t.Errorf("%q = %+v", args, r)
		}
	}
	for _, args := range [][]string{{"help", "version"}, {"version", "--help"}} {
		r := runCLI("", false, args...)
		if r.code != 0 || !strings.HasPrefix(r.stdout, "usage: werft version\n") {
			t.Errorf("%q = %+v", args, r)
		}
	}
}

func TestUsageAlignsSummaries(t *testing.T) {
	longest := commands[0]
	for _, cmd := range commands {
		if len(cmd.name+" "+cmd.args) > len(longest.name+" "+longest.args) {
			longest = cmd
		}
	}
	if len(longest.name+" "+longest.args) <= commandColumn {
		t.Fatalf("no command overflows the column; the test checks nothing")
	}
	summaryColumn := 2 + commandColumn + 1
	lines := strings.Split(usage(), "\n")
	for _, cmd := range commands {
		i := slices.IndexFunc(lines, func(l string) bool { return strings.HasSuffix(l, " "+cmd.summary) })
		if i < 0 {
			t.Fatalf("usage has no line that ends in the summary of %s", cmd.name)
		}
		if got := strings.Index(lines[i], cmd.summary); got != summaryColumn {
			t.Errorf("summary of %s starts in column %d, want %d:\n%s", cmd.name, got, summaryColumn, lines[i])
		}
		if cmd.name == longest.name && lines[i-1] != "  "+strings.TrimSpace(cmd.name+" "+cmd.args) {
			t.Errorf("longest command %s is not alone on the line above its summary: %q", cmd.name, lines[i-1])
		}
	}
}

// TestHelpJSONMarksTheAgentSurface checks what the hook of the werft plugin
// reads from werft --json help: the agent commands, which are those
// guide.txt names, and the kind and the user-only mark of each flag.
func TestHelpJSONMarksTheAgentSurface(t *testing.T) {
	r := runCLI("", false, "--json", "help")
	var doc struct {
		Commands []commandJSON
		Flags    []flagJSON
	}
	if err := json.Unmarshal([]byte(r.stdout), &doc); err != nil || r.code != 0 {
		t.Fatalf("werft --json help = %+v: %v", r, err)
	}
	var agent []string
	flags := map[string]flagJSON{}
	for _, cmd := range doc.Commands {
		if cmd.Agent {
			agent = append(agent, cmd.Name)
		}
		for _, f := range cmd.Flags {
			flags[cmd.Name+" "+f.Name] = f
		}
	}
	slices.Sort(agent)
	if want := guideAgentCommands(t); !slices.Equal(agent, want) {
		t.Errorf("agent commands = %v; guide.txt names %v", agent, want)
	}
	for name, want := range map[string]flagJSON{
		"images prune":  {Boolean: true, UserOnly: true},
		"images y":      {Boolean: true, UserOnly: true},
		"images yes":    {Boolean: true, UserOnly: true},
		"lease view":    {Boolean: true, UserOnly: true},
		"lease desktop": {Boolean: true},
		"lease owner":   {},
		"lease for":     {},
		"release owner": {},
	} {
		got, ok := flags[name]
		if !ok || got.Boolean != want.Boolean || got.UserOnly != want.UserOnly {
			t.Errorf("flag %s = %+v (listed %v); want boolean %v, user_only %v", name, got, ok, want.Boolean, want.UserOnly)
		}
	}
	if len(doc.Flags) != 1 || doc.Flags[0].Name != "json" || !doc.Flags[0].Boolean {
		t.Errorf("global flags = %+v; want json, boolean", doc.Flags)
	}

	for _, cmd := range commands {
		for _, name := range cmd.userFlags {
			if _, ok := flags[cmd.name+" "+name]; !ok {
				t.Errorf("userFlags of %s names %q, which is no flag of it", cmd.name, name)
			}
		}
	}
	for _, listed := range doc.Commands {
		var one commandJSON
		if err := json.Unmarshal([]byte(runCLI("", false, "--json", "help", listed.Name).stdout), &one); err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(listed, one) {
			t.Errorf("werft --json help %s = %+v; the list gives %+v", listed.Name, one, listed)
		}
	}
}

// TestOwnerCommandFlags pins the flags of the commands whose lease or owner
// the hook of the werft plugin checks: it knows only --owner and the lease
// id. A new flag that changes which lease or owner the command acts on must
// be in userFlags, or the hook needs an owner rule for it first.
func TestOwnerCommandFlags(t *testing.T) {
	for name, want := range map[string][]string{
		"lease":   {"cpus", "desktop", "for", "memory", "owner", "session", "stock", "tier", "view"},
		"extend":  {"for"},
		"release": {"owner"},
	} {
		cmd, _ := lookup(name)
		var got []string
		flagsOf(cmd).VisitAll(func(f *flag.Flag) { got = append(got, f.Name) })
		if !slices.Equal(got, want) {
			t.Errorf("werft %s has the flags %v, not %v: decide whether a new flag changes which lease or owner it acts on; then add it to userFlags, or give the hook of the werft plugin an owner rule for it first, and update this list", name, got, want)
		}
	}
}

// TestHelpJSONDoesNoWork runs werft --json help with empty state and config
// directories: it runs every handler up to parseFlags, so a handler that
// works before it writes there. One that dials libvirt there panics, as
// flagsOf gives it no dial.
func TestHelpJSONDoesNoWork(t *testing.T) {
	state, config := t.TempDir(), t.TempDir()
	t.Setenv("XDG_STATE_HOME", state)
	t.Setenv("XDG_CONFIG_HOME", config)
	if r := runCLI("", false, "--json", "help"); r.code != 0 {
		t.Fatalf("werft --json help = %+v", r)
	}
	for _, dir := range []string{state, config} {
		if entries, _ := os.ReadDir(dir); len(entries) != 0 {
			t.Errorf("werft --json help wrote %v into %s; a handler works before parseFlags", entries, dir)
		}
	}
}

// guideAgentCommands are the commands of the sentence "Use only werft ..."
// of guide.txt.
func guideAgentCommands(t *testing.T) []string {
	t.Helper()
	text := strings.Join(strings.Fields(guide), " ")
	_, after, ok := strings.Cut(text, "Use only werft ")
	sentence, _, _ := strings.Cut(after, ".")
	if !ok {
		t.Fatal("guide.txt has no sentence that starts with \"Use only werft\"")
	}
	names := strings.Split(strings.ReplaceAll(sentence, " and ", ", "), ", ")
	slices.Sort(names)
	return names
}

func TestHelpJSON(t *testing.T) {
	for _, args := range [][]string{{"--json"}, {"--json", "help"}, {"--json", "-h"}} {
		r := runCLI("", false, args...)
		var doc struct {
			Commands  []struct{ Name, Args, Summary string }
			ExitCodes map[string]int `json:"exit_codes"`
		}
		if err := json.Unmarshal([]byte(r.stdout), &doc); err != nil {
			t.Fatalf("%q: stdout is no JSON: %q", args, r.stdout)
		}
		if r.code != 0 || len(doc.Commands) != len(commands) || doc.Commands[len(doc.Commands)-1].Name != "version" ||
			doc.ExitCodes["ok"] != 0 || doc.ExitCodes["needs_confirmation"] != 5 {
			t.Errorf("%q = %+v", args, doc)
		}
	}
	for _, args := range [][]string{{"--json", "help", "version"}, {"--json", "version", "-h"}} {
		r := runCLI("", false, args...)
		var doc struct{ Name, Summary string }
		if err := json.Unmarshal([]byte(r.stdout), &doc); err != nil {
			t.Fatalf("%q: stdout is no JSON: %q", args, r.stdout)
		}
		if r.code != 0 || doc.Name != "version" || doc.Summary == "" {
			t.Errorf("%q = %+v", args, doc)
		}
	}
}

func TestConfirm(t *testing.T) {
	tests := []struct {
		name  string
		yes   bool
		tty   bool
		input string
		want  failure.Kind
	}{
		{"--yes skips the question", true, false, "", ""},
		{"no terminal", false, false, "y\n", failure.NeedsConfirmation},
		{"terminal, yes", false, true, "y\n", ""},
		{"terminal, YES", false, true, "YES\n", ""},
		{"terminal, no", false, true, "n\n", failure.NeedsConfirmation},
		{"terminal, end of input", false, true, "", failure.NeedsConfirmation},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var errOut bytes.Buffer
			c := &cli{stdin: strings.NewReader(tt.input), stderr: &errOut, tty: tt.tty}
			err := c.confirm(tt.yes, "reset vm1")
			if got := failure.KindOf(err); got != tt.want {
				t.Fatalf("confirm = %v, want kind %q", err, tt.want)
			}
			if !tt.tty && err != nil && !strings.Contains(err.Error(), "--yes") {
				t.Errorf("error does not name --yes: %v", err)
			}
			if asked := strings.Contains(errOut.String(), "[y/N]"); asked != (tt.tty && !tt.yes) {
				t.Errorf("prompt shown = %v", asked)
			}
		})
	}
}

func TestProvisionUsage(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	tests := []struct {
		args []string
		want string
	}{
		{[]string{"provision"}, "provision takes one or more build VM names"},
		{[]string{"provision", "a", "b"}, "no recipe for a"},
		{[]string{"provision", "a", "a"}, "a is named twice"},
		{[]string{"provision", "a", "ubuntu-26-04-full"}, "provision its build VM, ubuntu-26-04"},
		{[]string{"provision", "--key", "/media/tester/KEYSTICK", "a", "b"}, "--key takes one build VM"},
		{[]string{"provision", "ubuntu-26-04-full"}, "provision its build VM, ubuntu-26-04"},
		{[]string{"provision", "ubuntu-26-04"}, "no recipe for ubuntu-26-04"},
		{[]string{"prepare", "omarchy-full"}, "prepare its build VM, omarchy"},
		{[]string{"provision", "-y"}, "provision takes one or more build VM names"},
		{[]string{"prepare", "-y"}, "prepare takes one build VM name"},
		{[]string{"migrate", "-y"}, "migrate takes one build VM name"},
		{[]string{"provision", "ubuntu-26-04", "--key", "/media/tester/KEYSTICK"}, "flags go before the name: werft provision [flags] <name>..."},
		{[]string{"prepare", "omarchy", "-y"}, "flags go before the name: werft prepare [flags] <name>"},
		{[]string{"seal", "vm", "provision-base", "-y"}, "flags go before the name: werft seal [flags] <build-vm> <label>"},
		{[]string{"seal", "vm", "--recipe", "/none.toml", "provision-base"}, "flags go before the name: werft seal [flags] <build-vm> <label>"},
		{[]string{"migrate", "vm", "--yes"}, "flags go before the name: werft migrate [flags] <name>"},
		{[]string{"reset", "vm", "-y"}, "flags go before the name: werft reset [flags] <name> [label]"},
		{[]string{"snapshot", "vm", "--replace"}, "flags go before the name: werft snapshot [flags] <name> [label]"},
		{[]string{"start", "vm", "--view"}, "flags go before the name: werft start [flags] <name>"},
		{[]string{"stop", "vm", "-f"}, "flags go before the name: werft stop [flags] <name>"},
	}
	for _, tt := range tests {
		r := runCLI("", false, tt.args...)
		if r.code != 2 || !strings.Contains(r.stderr, tt.want) {
			t.Errorf("%q = %+v, want exit 2 with %q", tt.args, r, tt.want)
		}
	}
	r := runCLI("", false, "provision", "--recipe", "/none.toml", "ubuntu-26-04")
	if r.code != 3 || !strings.Contains(r.stderr, "/none.toml does not exist") {
		t.Errorf("missing recipe = %+v", r)
	}
}
