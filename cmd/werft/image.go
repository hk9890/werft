package main

import (
	"context"
	"encoding/base64"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"os/user"
	"strings"
	"syscall"
	"text/tabwriter"
	"time"

	"github.com/hk9890/werft/internal/config"
	"github.com/hk9890/werft/internal/failure"
	"github.com/hk9890/werft/internal/guest"
	"github.com/hk9890/werft/internal/image"
	"github.com/hk9890/werft/internal/lease"
	"github.com/hk9890/werft/internal/recipe"
	"github.com/hk9890/werft/internal/secret"
	"github.com/hk9890/werft/internal/state"
)

func (c *cli) cmdSeal(args []string) error {
	fs := flag.NewFlagSet("seal", flag.ContinueOnError)
	var yes bool
	fs.BoolVar(&yes, "yes", false, "reset the build VM to the label without asking")
	fs.BoolVar(&yes, "y", false, "short for --yes")
	recipePath := fs.String("recipe", "", "the recipe whose guest_password gives the disk password of a LUKS build VM; default: the recipe config.toml names for the image")
	if err := c.parseFlags(fs, "seal", args); err != nil {
		return err
	}
	if err := flagsBeforeNames(fs, "seal", "<build-vm> <label>"); err != nil {
		return err
	}
	if fs.NArg() != 2 {
		return failure.New(failure.Usage, "seal takes a build VM name and a label")
	}
	name, label := fs.Arg(0), fs.Arg(1)
	cfg, err := loadConfig()
	if err != nil {
		return err
	}
	dir, err := state.Root()
	if err != nil {
		return err
	}
	h, done, err := c.lockedHypervisor(name)
	if err != nil {
		return err
	}
	defer done()
	s, err := image.Plan(h, name, label)
	if err != nil {
		return err
	}
	if err := image.Writable(dir.Images()); err != nil {
		return err
	}
	werftKey, err := publicWerftKey(dir.SSHKey())
	if err != nil {
		return err
	}
	var spec secret.Spec
	if s.LUKS {
		if spec, err = diskPasswordSpec(cfg, *recipePath, s.Image, s.BuildVM); err != nil {
			return err
		}
	}
	if err := c.confirm(yes, fmt.Sprintf("Seal resets %s to '%s'. Everything written since is lost. Seal it?", name, label)); err != nil {
		return err
	}
	shell, key, cleanup, err := c.rootShell()
	if err != nil {
		return err
	}
	defer cleanup()
	u, err := user.Current()
	if err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	rec, err := s.Run(image.Env{
		Ctx: ctx, H: h, Shell: shell, Key: key,
		Pool: cfg.Pool, PoolPath: cfg.PoolPath(), Catalog: dir.Images(),
		User: u.Username, WerftKey: werftKey, Families: cfg.Families,
		Global:       globalLock(dir),
		DiskPassword: spec, Secrets: c.secretStore(), Terminal: prompter{c},
		Now: time.Now, Out: c.stderr,
	})
	if err != nil {
		return err
	}
	c.output(rec, func(w io.Writer) {
		_, _ = fmt.Fprintf(w, "%s sealed: image %s, tier %s, version %s\n", rec.Name, rec.Image, rec.Tier, rec.Version)
	})
	return nil
}

// diskPasswordSpec says where the disk password of the LUKS build VM vm
// comes from: guest_password of the recipe at path, else of the recipe of
// imageName, its build VM without -full, as provision reads it, else the
// terminal.
func diskPasswordSpec(cfg config.Config, path, imageName, vm string) (secret.Spec, error) {
	var spec secret.Spec
	if path == "" {
		path = cfg.RecipeFor(imageName)
	}
	if path != "" {
		var err error
		if spec, err = recipe.GuestPassword(path); err != nil {
			return secret.Spec{}, err
		}
	}
	if spec.Prompt == "" {
		spec.Prompt = "Disk password of " + vm
	}
	return spec, nil
}

func (c *cli) cmdImages(args []string) error {
	fs := flag.NewFlagSet("images", flag.ContinueOnError)
	prune := fs.Bool("prune", false, "delete the old stock versions that no lease uses")
	var yes bool
	fs.BoolVar(&yes, "yes", false, "prune without asking")
	fs.BoolVar(&yes, "y", false, "short for --yes")
	if err := c.parseFlags(fs, "images", args); err != nil {
		return err
	}
	if fs.NArg() != 0 {
		return failure.New(failure.Usage, "images takes no arguments")
	}
	if yes && !*prune {
		return failure.New(failure.Usage, "--yes needs --prune")
	}
	dir, err := state.Root()
	if err != nil {
		return err
	}
	if *prune {
		return c.pruneImages(dir, yes)
	}
	records, err := image.Load(dir.Images())
	if err != nil {
		return err
	}
	if records == nil {
		records = []image.Record{}
	}
	c.output(records, func(w io.Writer) {
		if len(records) == 0 {
			_, _ = fmt.Fprintln(w, "no stock images; werft seal <build VM> provision-base makes one")
			return
		}
		tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
		_, _ = fmt.Fprintln(tw, "NAME\tIMAGE\tTIER\tVERSION\tDATE (UTC)\tUSER")
		for _, r := range records {
			_, _ = fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\n", r.Name, r.Image, r.Tier, r.Version, r.Date.UTC().Format("2006-01-02 15:04"), r.User)
		}
		_ = tw.Flush()
	})
	return nil
}

// pruneImages runs the reap pass, then deletes the old stock versions that
// no lease uses, after the confirmation. The reap pass first frees the
// versions of expired leases.
func (c *cli) pruneImages(dir state.Dir, yes bool) error {
	h, err := c.hypervisor()
	if err != nil {
		return err
	}
	defer func() { _ = h.Close() }()
	c.reapFirst(c.leaseEnv(h, dir))
	e := image.PruneEnv{
		H: h, Catalog: dir.Images(),
		Leased: func() (map[string]bool, error) { return lease.Stocks(h) },
		Global: globalLock(dir),
		Out:    c.stderr,
	}
	planned, err := image.Prunable(e)
	if err != nil {
		return err
	}
	removed := []image.Record{}
	if len(planned) > 0 {
		names := make([]string, len(planned))
		for i, r := range planned {
			names[i] = r.Name
		}
		if err := c.confirm(yes, fmt.Sprintf("Prune deletes the disk, NVRAM and record of %s. Delete them?", strings.Join(names, ", "))); err != nil {
			return err
		}
		if removed, err = image.Prune(e, planned); err != nil {
			return err
		}
	}
	c.output(map[string][]image.Record{"removed": removed}, func(w io.Writer) {
		if len(removed) == 0 {
			_, _ = fmt.Fprintln(w, "nothing to prune: each old stock version is the newest of its image and tier, or a lease uses it")
			return
		}
		for _, r := range removed {
			_, _ = fmt.Fprintf(w, "%s removed\n", r.Name)
		}
	})
	return nil
}

// publicWerftKey is the type and base64 of the public half of the werft key at
// path, without the comment; empty when there is no key pair. Seal removes
// this key from the image, so a pair whose public half it cannot read is an
// error: the image would keep the key.
func publicWerftKey(path string) (string, error) {
	data, err := os.ReadFile(path + ".pub")
	if errors.Is(err, os.ErrNotExist) {
		if _, perr := os.Lstat(path); errors.Is(perr, os.ErrNotExist) {
			return "", nil
		}
	}
	fields := strings.Fields(string(data))
	if err == nil && len(fields) < 2 {
		err = errors.New("it holds no key")
	}
	if err == nil {
		_, err = base64.StdEncoding.DecodeString(fields[1])
	}
	if err != nil {
		key := guest.Word(path)
		return "", failure.Wrap(failure.Failed, err, "cannot read the public werft key %s.pub, and without it the image would keep that key; make it again with ssh-keygen -y -f %s > %s, then seal again", path, key, guest.Word(path+".pub"))
	}
	return fields[0] + " " + fields[1], nil
}
