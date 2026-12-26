package main

import (
	"flag"
	"fmt"
	"io"
	"text/tabwriter"
	"time"

	"github.com/hk9890/werft/internal/failure"
	"github.com/hk9890/werft/internal/lease"
)

// meminfo is where the kernel gives the memory of the host. Tests change it.
var meminfo = "/proc/meminfo"

func (c *cli) cmdMemory(args []string) error {
	fs := flag.NewFlagSet("memory", flag.ContinueOnError)
	if err := c.parseFlags(fs, "memory", args); err != nil {
		return err
	}
	if fs.NArg() != 0 {
		return failure.New(failure.Usage, "memory takes no arguments")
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
	e.MaxVMMemory = cfg.MaxVMMemoryMiB << 20
	m, err := lease.ReadMemoryUse(e, meminfo)
	if err != nil {
		return err
	}
	c.output(m, func(w io.Writer) {
		tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
		_, _ = fmt.Fprintf(tw, "host\t%d MiB, %d MiB available\n", m.Host.TotalMiB, m.Host.AvailableMiB)
		_, _ = fmt.Fprintf(tw, "swap\t%d MiB, %d MiB free\n", m.Host.SwapTotalMiB, m.Host.SwapFreeMiB)
		_, _ = fmt.Fprintf(tw, "VMs\t%d MiB of at most %d MiB, %d MiB free for new leases\n", m.UsedMiB, m.LimitMiB, m.FreeMiB)
		_ = tw.Flush()
		if len(m.VMs) == 0 {
			return
		}
		_, _ = fmt.Fprintln(w)
		_, _ = fmt.Fprintln(tw, "VM\tSTATE\tMIB\tLEASE\tOWNER\tCREATED\tEXPIRY\tSESSION")
		for _, v := range m.VMs {
			_, _ = fmt.Fprintf(tw, "%s\t%s\t%d\t%s\t%s\t%s\t%s\t%s\n", v.Domain, v.State, v.MemoryMiB, orDash(v.ID), orDash(v.Owner), timeText(v.Created), timeText(v.Expiry), orDash(v.Session))
		}
		_ = tw.Flush()
	})
	return nil
}

// timeText is t in the time zone of the host, or "-" when it is unknown.
func timeText(t time.Time) string {
	if t.IsZero() {
		return "-"
	}
	return t.Local().Format("2006-01-02 15:04")
}
