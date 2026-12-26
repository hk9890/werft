package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/hk9890/werft/internal/failure"
	"github.com/hk9890/werft/internal/guest"
	"github.com/hk9890/werft/internal/pipeline"
	"github.com/hk9890/werft/internal/secret"
	"github.com/hk9890/werft/internal/virt"
)

// cli is one invocation: its streams, whether stdin is a terminal, and the
// global flags.
type cli struct {
	stdin  io.Reader
	stdout io.Writer
	stderr io.Writer
	tty    bool
	json   bool
	// readSecret reads a line from the terminal without echo.
	readSecret func() (string, error)
	dial       func() (virt.Hypervisor, error)
	// shell makes the shell that logs in to a guest with the settings of o.
	shell func(o guest.OpenSSH) guest.Shell
	// host makes what the steps of prepare and provision use on the host,
	// for the login user; out gets the output of the host tools.
	host func(user string, out io.Writer) pipeline.Host
	// openViewer opens a detached viewer window on a domain.
	openViewer func(domain string) error
	// startDetached starts a program of the user that outlives werft, and
	// does not wait for it.
	startDetached func(program string, stdin, log *os.File) error
	// earlierViewer reports a viewer window left open on a domain;
	// diskOpened makes, before the start of a build VM, the probe that says
	// whether its disk is open already. werft start uses both, and lease and
	// reboot use the first; nil skips each.
	earlierViewer func(domain string) bool
	diskOpened    func(ctx context.Context, h virt.Hypervisor, domain string) func() bool
	sleep         func(time.Duration)
	// secrets is the keyring and pass; nil means those of the host.
	secrets secret.Store
	// describe, when set, gets the flag set of the command instead of a
	// parse: parseFlags then ends the command before it does anything.
	describe func(fs *flag.FlagSet)
}

type command struct {
	name    string
	args    string
	summary string
	// agent is set for a command that an agent may run without a question,
	// with any arguments but its userFlags, and harm no lease of another
	// agent: the commands
	// guide.txt names. The hook of the werft plugin reads it from
	// werft --json help, and checks the owner only for lease, extend and
	// release, by name. A new command that makes, extends or destroys a
	// lease by id or owner stays false until the hook knows its owner rule.
	// The commands that use the VM of a lease id check no owner: they reach
	// no more than ssh into that lease, which the hook allows for every live
	// lease.
	agent bool
	// userFlags are the flags of an agent command that only the user may
	// give: they delete, confirm or open a window.
	userFlags []string
	run       func(c *cli, args []string) error
}

// commands is filled in init, because the help command lists them.
var commands []command

func init() {
	commands = []command{
		{name: "click", args: "<lease-id> <x> <y> [--button left|middle|right|wheel-up|wheel-down] [--count n]", summary: "click at a pixel of the screen of a lease, or turn the wheel there", agent: true, run: (*cli).cmdClick},
		{name: "completion", args: "<shell>", summary: "print the zsh completion script: source <(werft completion zsh)", run: (*cli).cmdCompletion},
		{name: "extend", args: "<lease-id> [--for duration]", summary: "move the expiry of a lease by --for (default 4h)", agent: true, run: (*cli).cmdExtend},
		{name: "guide", summary: "print how an agent leases a VM, uses it and gives it back", agent: true, run: (*cli).cmdGuide},
		{name: "help", args: "[command]", summary: "show the usage of werft or of one command", agent: true, run: (*cli).cmdHelp},
		{name: "images", args: "[--prune] [--yes]", summary: "list the stock images: image, tier, version, date; --prune deletes the old versions no lease uses", agent: true, userFlags: []string{"prune", "yes", "y"}, run: (*cli).cmdImages},
		{name: "key", args: "<lease-id> <combination>...", summary: "press keys in a lease, such as ctrl+shift+t or enter", agent: true, run: (*cli).cmdKey},
		{name: "lease", args: "<image> [--tier plain|full] [--stock name] [--memory mib] [--cpus n] [--for duration] [--owner o] [--session s] [--desktop] [--view]", summary: "lease a disposable VM from a stock image, the newest by default; returns when SSH answers; --desktop also logs in to the desktop", agent: true, userFlags: []string{"view"}, run: (*cli).cmdLease},
		{name: "leases", summary: "list the leases: id, owner, image, tier, state, address, expiry, session; releases expired ones first", agent: true, run: (*cli).cmdLeases},
		{name: "list", summary: "list all VMs: state, disk use, reset points, LUKS marker, address", run: (*cli).cmdList},
		{name: "memory", summary: "show the memory of the host, the memory limit of all VMs, and each VM that uses memory, with its lease, owner, expiry and session; changes nothing", agent: true, run: (*cli).cmdMemory},
		{name: "migrate", args: "[--yes] <name>", summary: "convert the UEFI variables of a shut-off VM from raw to qcow2, so it can take reset points", run: (*cli).cmdMigrate},
		{name: "prepare", args: "[--yes] [--recipe file] <name>", summary: "make a stock install the base provision starts from: werft key and your own key, hostname, provision-base", run: (*cli).cmdPrepare},
		{name: "provision", args: "[--yes] [--recipe file] [--key mount] <name>...", summary: "run the recipe on each <name> from provision-base and keep the result as <name>-full; <name> then goes back to the reset point of the recipe; several names run one after another, with every question and secret asked first", run: (*cli).cmdProvision},
		{name: "reap", summary: "release expired leases, lease VMs without a lease directory, and lease directories without a VM", agent: true, run: (*cli).cmdReap},
		{name: "reboot", args: "<lease-id> [--force]", summary: "restart the VM of a lease; returns when SSH, and the desktop if it ran, are back", agent: true, run: (*cli).cmdReboot},
		{name: "release", args: "[--owner o] [lease-id]", summary: "destroy a lease: its VM, disk and key; --owner destroys every lease of that owner; a second release succeeds", agent: true, run: (*cli).cmdRelease},
		{name: "reset", args: "[--yes] <name> [label]", summary: "roll a shut-off VM back to a reset point (default label: clean-install)", run: (*cli).cmdReset},
		{name: "run", args: "<lease-id> <shell-command>", summary: "run one quoted command in a lease, in its desktop session when it has one", agent: true, run: (*cli).cmdRun},
		{name: "screenshot", args: "<lease-id> [--region wxh+x+y]", summary: "save the screen of a lease as a PNG file and print its path", agent: true, run: (*cli).cmdScreenshot},
		{name: "seal", args: "[--yes] [--recipe file] <build-vm> <label>", summary: "make a new stock image version from a reset point of a build VM; provision-base gives the plain tier, clean on <x>-full the full tier and then deletes <x>-full", run: (*cli).cmdSeal},
		{name: "snapshot", args: "[--replace] [--yes] <name> [label]", summary: "take a reset point of a shut-off VM (default label: clean-install); --replace retakes one and asks first", run: (*cli).cmdSnapshot},
		{name: "snapshots", args: "<name>", summary: "list the reset points of a VM", run: (*cli).cmdSnapshots},
		{name: "start", args: "[--view] <name>", summary: "start a VM headless, type the disk password of an encrypted one, and wait for its address; --view also opens virt-viewer", run: (*cli).cmdStart},
		{name: "stop", args: "[--force] <name>", summary: "ACPI shutdown and wait; --force forces the VM off at once", run: (*cli).cmdStop},
		{name: "type", args: "<lease-id> <text>", summary: "type one quoted text in a lease, on its own keyboard layout", agent: true, run: (*cli).cmdType},
		{name: "version", summary: "print the werft version", run: (*cli).cmdVersion},
	}
}

// exitCodes is the exit-code contract. guide.txt states it for agents.
var exitCodes = map[failure.Kind]int{
	failure.Failed:            1,
	failure.Usage:             2,
	failure.NotFound:          3,
	failure.Conflict:          4,
	failure.NeedsConfirmation: 5,
	failure.NoCapacity:        6,
	failure.Timeout:           7,
	failure.ChecksFailed:      8,
	failure.Unsupported:       9,
	failure.SecretUnavailable: 10,
	failure.CommandFailed:     11,
}

func exitCode(err error) int {
	if err == nil {
		return 0
	}
	if code, ok := exitCodes[failure.KindOf(err)]; ok {
		return code
	}
	return 1
}

func (c *cli) run(args []string) int {
	args = c.globalFlags(args)
	err := c.dispatch(args)
	if errors.Is(err, errHelpShown) {
		return 0
	}
	if err != nil {
		c.reportError(err)
	}
	return exitCode(err)
}

// globalFlags takes --json out of args, wherever it stands before "--".
// werft --json help lists it in globalFlagsJSON.
func (c *cli) globalFlags(args []string) []string {
	var rest []string
	for i, a := range args {
		if a == "--" {
			return append(rest, args[i:]...)
		}
		if a == "--json" {
			c.json = true
			continue
		}
		rest = append(rest, a)
	}
	return rest
}

func (c *cli) dispatch(args []string) error {
	if len(args) == 0 {
		args = []string{"help"}
	}
	name, rest := args[0], args[1:]
	if name == "-h" || name == "--help" {
		name = "help"
	}
	cmd, ok := lookup(name)
	if !ok {
		return failure.New(failure.Usage, "unknown command %q; run 'werft help'", name)
	}
	return cmd.run(c, rest)
}

func lookup(name string) (command, bool) {
	i := slices.IndexFunc(commands, func(cmd command) bool { return cmd.name == name })
	if i < 0 {
		return command{}, false
	}
	return commands[i], true
}

// resultWritten is the error of a command that printed its result already,
// with the error in it, such as the summary of a batch with a failed VM.
// Under --json that stays the one document on stdout; the error sets the
// exit code.
type resultWritten struct{ error }

func (e resultWritten) Unwrap() error { return e.error }

func (c *cli) reportError(err error) {
	if c.json && errors.As(err, new(resultWritten)) {
		return
	}
	if c.json {
		c.writeJSON(map[string]any{"error": errorDoc(err)})
		return
	}
	_, _ = fmt.Fprintln(c.stderr, "werft:", err)
}

// errorDoc is the value of "error" in a JSON document.
func errorDoc(err error) map[string]string {
	return map[string]string{"kind": string(failure.KindOf(err)), "message": err.Error()}
}

func (c *cli) writeJSON(v any) {
	enc := json.NewEncoder(c.stdout)
	enc.SetIndent("", "  ")
	enc.SetEscapeHTML(false)
	_ = enc.Encode(v)
}

// output writes v as JSON with --json, else calls text.
func (c *cli) output(v any, text func(w io.Writer)) {
	if c.json {
		c.writeJSON(v)
		return
	}
	text(c.stdout)
}

// parseFlags parses the flags of command name. -h prints the command's usage,
// as JSON with --json, and ends the command with errHelpShown. With
// c.describe set, it hands the flag set to describe and ends the command
// the same way: werft --json help reads the flags of each command so.
func (c *cli) parseFlags(fs *flag.FlagSet, name string, args []string) error {
	fs.SetOutput(io.Discard)
	if c.describe != nil {
		c.describe(fs)
		return errHelpShown
	}
	err := fs.Parse(args)
	if errors.Is(err, flag.ErrHelp) {
		cmd, _ := lookup(name)
		c.output(commandHelpJSON(cmd, fs), func(w io.Writer) { _, _ = fmt.Fprint(w, commandUsage(cmd, fs)) })
		return errHelpShown
	}
	if err != nil {
		return failure.New(failure.Usage, "%s: %v", name, err)
	}
	return nil
}

// flagsBeforeNames refuses a flag after the first name, such as
// "werft reset vm -y": the flag package stops at the first name, so the
// command would read the flag as a name. names is the usage of the names.
func flagsBeforeNames(fs *flag.FlagSet, command, names string) error {
	if fs.NArg() > 1 && slices.ContainsFunc(fs.Args()[1:], func(a string) bool { return strings.HasPrefix(a, "-") }) {
		return failure.New(failure.Usage, "flags go before the name: werft %s [flags] %s", command, names)
	}
	return nil
}

// errHelpShown ends a command whose usage was asked for; run treats it as
// success.
var errHelpShown = errors.New("help shown")

// confirm asks question on the terminal unless yes is set. Without a
// terminal it fails with needs_confirmation and names --yes, so an agent
// never waits on a prompt.
func (c *cli) confirm(yes bool, question string) error {
	if yes {
		return nil
	}
	if !c.tty {
		return failure.New(failure.NeedsConfirmation, "%s: needs confirmation and stdin is no terminal; pass --yes", question)
	}
	_, _ = fmt.Fprintf(c.stderr, "%s [y/N] ", question)
	line, _ := bufio.NewReader(c.stdin).ReadString('\n')
	switch strings.ToLower(strings.TrimSpace(line)) {
	case "y", "yes":
		return nil
	}
	return failure.New(failure.NeedsConfirmation, "%s: not confirmed", question)
}
