package main

import (
	"flag"
	"fmt"
	"io"

	"github.com/hk9890/werft/internal/failure"
	"github.com/hk9890/werft/internal/resetpoint"
	"github.com/hk9890/werft/internal/state"
	"github.com/hk9890/werft/internal/virt"
)

// lockedHypervisor connects to libvirt and takes the domain lock of name.
// close releases both.
func (c *cli) lockedHypervisor(name string) (virt.Hypervisor, func(), error) {
	dir, err := state.Root()
	if err != nil {
		return nil, nil, err
	}
	lock, err := dir.LockDomain(name)
	if err != nil {
		return nil, nil, err
	}
	h, err := c.hypervisor()
	if err != nil {
		_ = lock.Release()
		return nil, nil, err
	}
	return h, func() { _ = h.Close(); _ = lock.Release() }, nil
}

// nameAndLabel reads <name> [label]; the label defaults to clean-install.
func nameAndLabel(fs *flag.FlagSet, command string) (name, label string, err error) {
	if err := flagsBeforeNames(fs, command, "<name> [label]"); err != nil {
		return "", "", err
	}
	switch fs.NArg() {
	case 1:
		return fs.Arg(0), resetpoint.CleanInstall, nil
	case 2:
		return fs.Arg(0), fs.Arg(1), nil
	}
	return "", "", failure.New(failure.Usage, "%s takes a VM name and an optional label", command)
}

func (c *cli) cmdSnapshot(args []string) error {
	fs := flag.NewFlagSet("snapshot", flag.ContinueOnError)
	replace := fs.Bool("replace", false, "delete a reset point with the same label first; asks before it does")
	var yes bool
	fs.BoolVar(&yes, "yes", false, "replace without asking")
	fs.BoolVar(&yes, "y", false, "short for --yes")
	if err := c.parseFlags(fs, "snapshot", args); err != nil {
		return err
	}
	name, label, err := nameAndLabel(fs, "snapshot")
	if err != nil {
		return err
	}
	h, done, err := c.lockedHypervisor(name)
	if err != nil {
		return err
	}
	defer done()
	replaced, err := resetpoint.CheckTake(h, name, label, *replace)
	if err != nil {
		return err
	}
	if replaced {
		if err := c.confirm(yes, fmt.Sprintf("Replace the reset point '%s' of %s? The state it holds is lost.", label, name)); err != nil {
			return err
		}
	}
	if err := resetpoint.Take(h, name, label, *replace); err != nil {
		return err
	}
	c.output(map[string]any{"domain": name, "reset_point": label, "replaced": replaced}, func(w io.Writer) {
		_, _ = fmt.Fprintf(w, "%s reset point '%s' created\n  reset with: werft reset %s %s\n", name, label, name, label)
	})
	return nil
}

func (c *cli) cmdSnapshots(args []string) error {
	fs := flag.NewFlagSet("snapshots", flag.ContinueOnError)
	if err := c.parseFlags(fs, "snapshots", args); err != nil {
		return err
	}
	if fs.NArg() != 1 {
		return failure.New(failure.Usage, "snapshots takes one VM name")
	}
	name := fs.Arg(0)
	h, err := c.hypervisor()
	if err != nil {
		return err
	}
	defer func() { _ = h.Close() }()
	native, err := h.Snapshots(name)
	if failure.Is(err, failure.NotFound) {
		return failure.New(failure.NotFound, "unknown VM %s; werft list shows the VMs", name)
	}
	if err != nil {
		return err
	}
	c.output(map[string]any{"domain": name, "reset_points": nonNil(native)}, func(w io.Writer) {
		if len(native) == 0 {
			_, _ = fmt.Fprintf(w, "%s has no reset points\n", name)
		}
		for _, label := range native {
			_, _ = fmt.Fprintln(w, label)
		}
	})
	return nil
}

func nonNil(s []string) []string {
	if s == nil {
		return []string{}
	}
	return s
}

func (c *cli) cmdReset(args []string) error {
	fs := flag.NewFlagSet("reset", flag.ContinueOnError)
	var yes bool
	fs.BoolVar(&yes, "yes", false, "reset without asking")
	fs.BoolVar(&yes, "y", false, "short for --yes")
	if err := c.parseFlags(fs, "reset", args); err != nil {
		return err
	}
	name, label, err := nameAndLabel(fs, "reset")
	if err != nil {
		return err
	}
	h, done, err := c.lockedHypervisor(name)
	if err != nil {
		return err
	}
	defer done()
	if err := resetpoint.CheckRevert(h, name, label); err != nil {
		return err
	}
	if err := c.confirm(yes, fmt.Sprintf("Reset %s to '%s'? Everything written since is lost.", name, label)); err != nil {
		return err
	}
	c.progress("Resetting %s to '%s'", name, label)
	if err := resetpoint.Revert(h, name, label); err != nil {
		return err
	}
	c.output(map[string]string{"domain": name, "reset_point": label}, func(w io.Writer) {
		_, _ = fmt.Fprintf(w, "%s is back at '%s'\n", name, label)
	})
	return nil
}

func (c *cli) cmdMigrate(args []string) error {
	fs := flag.NewFlagSet("migrate", flag.ContinueOnError)
	var yes bool
	fs.BoolVar(&yes, "yes", false, "migrate without asking")
	fs.BoolVar(&yes, "y", false, "short for --yes")
	if err := c.parseFlags(fs, "migrate", args); err != nil {
		return err
	}
	if err := flagsBeforeNames(fs, "migrate", "<name>"); err != nil {
		return err
	}
	if fs.NArg() != 1 {
		return failure.New(failure.Usage, "migrate takes one build VM name")
	}
	name := fs.Arg(0)
	h, done, err := c.lockedHypervisor(name)
	if err != nil {
		return err
	}
	defer done()
	m, err := resetpoint.PlanMigration(h, name)
	if err != nil {
		return err
	}
	if err := c.confirm(yes, fmt.Sprintf("Move the UEFI variables of %s to qcow2? It keeps its current state and has no reset point after.", name)); err != nil {
		return err
	}
	if err := m.Run(h, c.progress); err != nil {
		return err
	}
	c.output(map[string]string{"domain": name, "nvram": m.QCOW2NVRAM()}, func(w io.Writer) {
		_, _ = fmt.Fprintf(w, "%s keeps its UEFI variables in qcow2 now; take a reset point with werft prepare %s or werft snapshot %s\n", name, name, name)
	})
	return nil
}
