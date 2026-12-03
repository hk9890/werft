package main

import (
	"flag"
	"fmt"
	"io"
	"maps"
	"slices"
	"strings"

	"github.com/hk9890/werft/internal/failure"
)

func (c *cli) cmdHelp(args []string) error {
	fs := flag.NewFlagSet("help", flag.ContinueOnError)
	if err := c.parseFlags(fs, "help", args); err != nil {
		return err
	}
	switch fs.NArg() {
	case 0:
		// helpJSON runs every handler up to parseFlags: only --json needs it.
		if c.json {
			c.writeJSON(helpJSON())
		} else {
			_, _ = fmt.Fprint(c.stdout, usage())
		}
		return nil
	case 1:
		cmd, ok := lookup(fs.Arg(0))
		if !ok {
			return failure.New(failure.Usage, "unknown command %q; run 'werft help'", fs.Arg(0))
		}
		return cmd.run(c, []string{"--help"})
	}
	return failure.New(failure.Usage, "help takes at most one command")
}

// commandJSON is a command in werft --json help. The hook of the werft
// plugin reads agent, and boolean and user_only of each flag, to let an
// agent run the agent commands: a rename makes it ask for each one. The
// help words -h, --help and -help, which every command reads, are not
// listed as flags.
type commandJSON struct {
	Name    string     `json:"name"`
	Args    string     `json:"args"`
	Summary string     `json:"summary"`
	Agent   bool       `json:"agent"`
	Flags   []flagJSON `json:"flags,omitempty"`
}

type flagJSON struct {
	Name    string `json:"name"`
	Usage   string `json:"usage"`
	Default string `json:"default"`
	// Boolean is a flag that takes no next word. A command flag also takes
	// =<value>, any value strconv.ParseBool reads; a global flag is only
	// the exact word.
	Boolean  bool `json:"boolean"`
	UserOnly bool `json:"user_only"`
}

func helpJSON() map[string]any {
	cmds := make([]commandJSON, len(commands))
	for i, cmd := range commands {
		cmds[i] = commandHelpJSON(cmd, flagsOf(cmd))
	}
	codes := map[failure.Kind]int{"ok": 0}
	maps.Copy(codes, exitCodes)
	return map[string]any{"commands": cmds, "flags": globalFlagsJSON, "exit_codes": codes}
}

func commandHelpJSON(cmd command, fs *flag.FlagSet) commandJSON {
	out := commandJSON{Name: cmd.name, Args: cmd.args, Summary: cmd.summary, Agent: cmd.agent}
	fs.VisitAll(func(f *flag.Flag) {
		b, ok := f.Value.(interface{ IsBoolFlag() bool })
		out.Flags = append(out.Flags, flagJSON{
			Name: f.Name, Usage: f.Usage, Default: f.DefValue,
			Boolean: ok && b.IsBoolFlag(), UserOnly: slices.Contains(cmd.userFlags, f.Name),
		})
	})
	return out
}

// globalFlagsJSON are the flags werft takes before or after any command:
// globalFlags reads them, as the exact word.
var globalFlagsJSON = []flagJSON{
	{Name: "json", Usage: "print one JSON document on stdout", Default: "false", Boolean: true},
}

// flagsOf returns the flag set of cmd: its handler stops at parseFlags.
func flagsOf(cmd command) *flag.FlagSet {
	var fs *flag.FlagSet
	c := &cli{stdin: strings.NewReader(""), stdout: io.Discard, stderr: io.Discard, describe: func(f *flag.FlagSet) { fs = f }}
	_ = cmd.run(c, nil)
	return fs
}

// commandColumn is the width of the command column in usage. A longer
// command puts its summary on the next line, so every summary starts in the
// same column.
const commandColumn = 24

func usage() string {
	var b strings.Builder
	b.WriteString("werft - disposable test VMs from stock images\n\n")
	b.WriteString("usage: werft [--json] <command> [arguments]\n\ncommands:\n")
	for _, cmd := range commands {
		call := strings.TrimSpace(cmd.name + " " + cmd.args)
		if len(call) > commandColumn {
			fmt.Fprintf(&b, "  %s\n  %-*s", call, commandColumn, "")
		} else {
			fmt.Fprintf(&b, "  %-*s", commandColumn, call)
		}
		fmt.Fprintf(&b, " %s\n", cmd.summary)
	}
	b.WriteString("\nglobal flags:\n")
	b.WriteString("  --json                   print one JSON document on stdout; on error\n")
	b.WriteString("                           {\"error\": {\"kind\": ..., \"message\": ...}}\n")
	b.WriteString("\nexit codes:\n")
	byCode := map[int]failure.Kind{0: "ok"}
	for kind, code := range exitCodes {
		byCode[code] = kind
	}
	for _, code := range slices.Sorted(maps.Keys(byCode)) {
		fmt.Fprintf(&b, "  %-3d %s\n", code, byCode[code])
	}
	return b.String()
}

func commandUsage(cmd command, fs *flag.FlagSet) string {
	var b strings.Builder
	fmt.Fprintf(&b, "usage: werft %s\n\n%s\n", strings.TrimSpace(cmd.name+" "+cmd.args), cmd.summary)
	var flags strings.Builder
	fs.SetOutput(&flags)
	fs.PrintDefaults()
	if flags.Len() > 0 {
		b.WriteString("\nflags:\n")
		b.WriteString(flags.String())
	}
	return b.String()
}
