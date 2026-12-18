package main

import (
	"bytes"
	"context"
	"errors"
	"flag"
	"fmt"
	"image"
	"io"
	"os"
	"os/signal"
	"slices"
	"strconv"
	"syscall"

	"github.com/hk9890/werft/internal/drive"
	"github.com/hk9890/werft/internal/failure"
	"github.com/hk9890/werft/internal/guest"
	"github.com/hk9890/werft/internal/lease"
	"github.com/hk9890/werft/internal/virt"
)

// useLease opens the hypervisor for a command that uses the running VM of
// lease id. done closes it.
func (c *cli) useLease(id string) (e lease.Env, l lease.Lease, done func(), err error) {
	if e, done, err = c.leaseHost(); err != nil {
		return lease.Env{}, lease.Lease{}, nil, err
	}
	if l, err = lease.Running(e, id); err != nil {
		done()
		return lease.Env{}, lease.Lease{}, nil, err
	}
	return e, l, done, nil
}

// interruptible makes SIGINT and SIGTERM end the context of e, so the command
// can end what it started in the VM. The commands that send input do not use
// it: a signal then ends them at once.
func interruptible(e *lease.Env) (stop func()) {
	e.Ctx, stop = signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	return stop
}

// idAndFlags parses the flags of command name, which may stand before and
// after each of its want positional arguments, and returns the arguments.
func (c *cli) idAndFlags(fs *flag.FlagSet, name string, args []string, want int, usage string) ([]string, error) {
	var got []string
	for {
		if err := c.parseFlags(fs, name, args); err != nil {
			return nil, err
		}
		if fs.NArg() == 0 {
			break
		}
		got = append(got, fs.Arg(0))
		args = fs.Args()[1:]
	}
	if len(got) != want {
		return nil, failure.New(failure.Usage, "%s takes %s", name, usage)
	}
	return got, nil
}

// ranJSON is the document of werft run. ExitCode is null when the connection
// failed, so nobody knows the status of the command.
type ranJSON struct {
	ExitCode *int              `json:"exit_code"`
	Stdout   string            `json:"stdout"`
	Stderr   string            `json:"stderr"`
	Error    map[string]string `json:"error,omitempty"`
}

// cmdRun takes the command as one argument, so the shell of the caller and
// the flag parsing of werft change nothing in it.
func (c *cli) cmdRun(args []string) error {
	fs := flag.NewFlagSet("run", flag.ContinueOnError)
	if err := c.parseFlags(fs, "run", args); err != nil {
		return err
	}
	if fs.NArg() != 2 {
		return failure.New(failure.Usage, "run takes one lease id and one command in quotes, such as werft run abc123 'ls -l'")
	}
	e, l, done, err := c.useLease(fs.Arg(0))
	if err != nil {
		return err
	}
	defer done()
	defer interruptible(&e)()
	var out, errOut bytes.Buffer
	stdout, stderr := c.stdout, c.stderr
	if c.json {
		stdout, stderr = &out, &errOut
	}
	err = e.Shell(l.SSHConfig).Run(e.Ctx, guest.Addr{User: l.User, Host: l.ID}, guest.SessionCommand(fs.Arg(1)), c.stdin, stdout, stderr)
	doc := ranJSON{Stdout: out.String(), Stderr: errOut.String()}
	var exit *guest.ExitError
	switch {
	case err == nil:
		doc.ExitCode = new(int)
	case errors.As(err, &exit):
		doc.ExitCode = &exit.Code
		err = failure.New(failure.CommandFailed, "the command in lease %s exited with status %d", l.ID, exit.Code)
	default:
		err = failure.Wrap(failure.Failed, err, "the connection to lease %s failed, so the command may or may not have run to its end", l.ID)
	}
	if err != nil {
		doc.Error = errorDoc(err)
		err = resultWritten{err}
	}
	c.output(doc, func(io.Writer) {})
	return err
}

func (c *cli) cmdReboot(args []string) error {
	fs := flag.NewFlagSet("reboot", flag.ContinueOnError)
	force := fs.Bool("force", false, "do not wait for what blocks the shutdown, such as a package installation")
	ids, err := c.idAndFlags(fs, "reboot", args, 1, "one lease id")
	if err != nil {
		return err
	}
	cfg, err := loadConfig()
	if err != nil {
		return err
	}
	e, done, err := c.leaseHost()
	if err != nil {
		return err
	}
	defer done()
	defer interruptible(&e)()
	e.Families = cfg.Families
	l, err := lease.Reboot(e, ids[0], *force)
	if err != nil {
		return err
	}
	c.output(l, func(w io.Writer) { _, _ = fmt.Fprintf(w, "lease %s is back; its ssh command is the same\n", l.ID) })
	return nil
}

func (c *cli) cmdScreenshot(args []string) error {
	fs := flag.NewFlagSet("screenshot", flag.ContinueOnError)
	region := fs.String("region", "", "save only this part of the screen, as <width>x<height>+<x>+<y> in pixels, such as 1280x720+0+100")
	ids, err := c.idAndFlags(fs, "screenshot", args, 1, "one lease id")
	if err != nil {
		return err
	}
	part, err := parseRegion(*region)
	if err != nil {
		return err
	}
	e, l, done, err := c.useLease(ids[0])
	if err != nil {
		return err
	}
	defer done()
	s, err := drive.Screenshot(e.H, l.Domain, e.Dir.Lease(l.ID), part, e.Now(), e.Sleep)
	if err != nil {
		return err
	}
	if s.Dark {
		c.progress("warning: the screen of lease %s shows no picture, also after a key press", l.ID)
	}
	c.output(s, func(w io.Writer) { _, _ = fmt.Fprintln(w, s.Path) })
	return nil
}

// parseRegion reads <width>x<height>+<x>+<y>; an empty text is an empty
// region.
func parseRegion(text string) (image.Rectangle, error) {
	if text == "" {
		return image.Rectangle{}, nil
	}
	var w, h, x, y int
	_, err := fmt.Sscanf(text, "%dx%d+%d+%d", &w, &h, &x, &y)
	if err != nil || fmt.Sprintf("%dx%d+%d+%d", w, h, x, y) != text || w <= 0 || h <= 0 || x < 0 || y < 0 {
		return image.Rectangle{}, failure.New(failure.Usage, "--region is <width>x<height>+<x>+<y>, such as 1280x720+0+100, not %q", text)
	}
	return image.Rect(x, y, x+w, y+h), nil
}

func (c *cli) cmdClick(args []string) error {
	fs := flag.NewFlagSet("click", flag.ContinueOnError)
	button := fs.String("button", string(virt.ButtonLeft), "the button: left, middle, right, wheel-up or wheel-down")
	count := fs.Int("count", 1, "how many times, from 1 to 100: 2 is a double click, and more turn a wheel further")
	got, err := c.idAndFlags(fs, "click", args, 3, "one lease id and the x and y of a pixel, such as werft click abc123 640 360")
	if err != nil {
		return err
	}
	x, errX := strconv.Atoi(got[1])
	y, errY := strconv.Atoi(got[2])
	if errX != nil || errY != nil {
		return failure.New(failure.Usage, "click takes the x and y of a pixel as whole numbers, not %s %s", got[1], got[2])
	}
	if !slices.Contains(drive.Buttons, virt.Button(*button)) {
		return failure.New(failure.Usage, "--button is left, middle, right, wheel-up or wheel-down, not %q", *button)
	}
	if *count < 1 || *count > 100 {
		return failure.New(failure.Usage, "--count is from 1 to 100, not %d", *count)
	}
	e, l, done, err := c.useLease(got[0])
	if err != nil {
		return err
	}
	defer done()
	if err := drive.Click(e.H, l.Domain, x, y, virt.Button(*button), *count, e.Sleep); err != nil {
		return err
	}
	c.sent(l)
	return nil
}

func (c *cli) cmdKey(args []string) error {
	fs := flag.NewFlagSet("key", flag.ContinueOnError)
	if err := c.parseFlags(fs, "key", args); err != nil {
		return err
	}
	if fs.NArg() < 2 {
		return failure.New(failure.Usage, "key takes one lease id and one or more key combinations, such as werft key abc123 ctrl+shift+t enter")
	}
	return c.keyboard(fs.Arg(0), func(ctx context.Context, k drive.Keyboard) error { return k.Press(ctx, fs.Args()[1:]) })
}

func (c *cli) cmdType(args []string) error {
	fs := flag.NewFlagSet("type", flag.ContinueOnError)
	if err := c.parseFlags(fs, "type", args); err != nil {
		return err
	}
	if fs.NArg() != 2 {
		return failure.New(failure.Usage, "type takes one lease id and one text in quotes, such as werft type abc123 'hello world'")
	}
	return c.keyboard(fs.Arg(0), func(ctx context.Context, k drive.Keyboard) error { return k.Type(ctx, fs.Arg(1)) })
}

// keyboard runs use with the keyboard of lease id.
func (c *cli) keyboard(id string, use func(context.Context, drive.Keyboard) error) error {
	e, l, done, err := c.useLease(id)
	if err != nil {
		return err
	}
	defer done()
	k := drive.Keyboard{H: e.H, Domain: l.Domain, Shell: e.Shell(l.SSHConfig), Addr: guest.Addr{User: l.User, Host: l.ID}, Sleep: e.Sleep}
	if err := use(e.Ctx, k); err != nil {
		return err
	}
	c.sent(l)
	return nil
}

// sent is the result of a command that sent input to l: text output has none.
func (c *cli) sent(l lease.Lease) {
	c.output(map[string]string{"id": l.ID}, func(io.Writer) {})
}
