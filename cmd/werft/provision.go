package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"text/tabwriter"
	"time"

	"github.com/hk9890/werft/internal/ansi"
	"github.com/hk9890/werft/internal/batch"
	"github.com/hk9890/werft/internal/config"
	"github.com/hk9890/werft/internal/failure"
	"github.com/hk9890/werft/internal/pipeline"
	"github.com/hk9890/werft/internal/recipe"
	"github.com/hk9890/werft/internal/resetpoint"
	"github.com/hk9890/werft/internal/secret"
	"github.com/hk9890/werft/internal/state"
	"github.com/hk9890/werft/internal/steps"
)

func (c *cli) cmdProvision(args []string) error {
	fs := flag.NewFlagSet("provision", flag.ContinueOnError)
	var yes bool
	fs.BoolVar(&yes, "yes", false, "reset a running build VM and replace <name>-full without asking")
	fs.BoolVar(&yes, "y", false, "short for --yes")
	recipePath := fs.String("recipe", "", "the recipe file of every build VM; default: the recipe config.toml names for each")
	key := fs.String("key", "", "the mount point of the stick the usb-passthrough step hands over, with one build VM only; default: its label under /media/$USER or /run/media/$USER")
	if err := c.parseFlags(fs, "provision", args); err != nil {
		return err
	}
	names, err := buildVMArgs(fs, "provision")
	if err != nil {
		return err
	}
	if *key != "" && len(names) > 1 {
		return failure.New(failure.Usage, "--key takes one build VM: after the first VM the stick comes back at its default mount point")
	}
	cfg, err := loadConfig()
	if err != nil {
		return err
	}
	recipes := make([]*recipe.Recipe, len(names))
	for i, name := range names {
		if recipes[i], err = provisionRecipe(cfg, name, *recipePath); err != nil {
			return err
		}
	}
	if *key != "" && !slices.ContainsFunc(recipes[0].Steps, func(s recipe.Step) bool { return s.Type == "usb-passthrough" }) {
		return failure.New(failure.Usage, "--key: the recipe %s has no usb-passthrough step", recipes[0].Path)
	}
	if len(names) > 1 {
		return c.provisionBatch(names, recipes, yes)
	}

	name := names[0]
	r, done, err := c.buildVMRun(name, yes, c.stderr)
	if err != nil {
		return err
	}
	defer done()
	r.KeyMount = *key
	p, err := c.provision(r, recipes[0])
	if err != nil {
		return err
	}
	c.output(p, func(w io.Writer) {
		_, _ = fmt.Fprintf(w, "%s is ready\n", p.Domain)
	})
	return nil
}

// provisionBatch provisions several build VMs, one at a time. Before the
// first VM changes it takes the locks and runs the checks of every VM, then
// asks the questions of every VM, then reads the secrets of every VM. Each
// secret is read once for the whole batch and kept in memory; a secret typed
// at the terminal is typed twice. Each run checks again before it starts,
// so it finds the USB stick that the run before gave back; without --yes it
// accepts only the questions that the preflight confirmed.
func (c *cli) provisionBatch(names []string, recipes []*recipe.Recipe, yes bool) error {
	dir, err := state.Root()
	if err != nil {
		return err
	}
	p := batchPrompter{prompter{c}, map[string]bool{}}
	answers := map[string]string{}
	unlocks := make([]func(), len(names))
	defer func() {
		for _, unlock := range unlocks {
			if unlock != nil {
				unlock()
			}
		}
	}()
	runs := make([]*pipeline.Run, len(names))
	results := make([]provisioned, len(names))
	jobs := make([]batch.Job, len(names))
	for i, name := range names {
		results[i] = provisioned{BuildVM: name}
		check := func() error {
			r, done, err := c.newBuildVMRun(name, yes, c.stderr, p, false)
			if err != nil {
				return err
			}
			defer done()
			if unlocks[i], err = lockBuildVM(dir, name); err != nil {
				return err
			}
			r.Answers = answers
			r.PasswordSpec = passwordSpec(recipes[i].GuestPassword, r.User, name)
			runs[i] = r
			return pipeline.Check(r, steps.FromRecipe(recipes[i]))
		}
		jobs[i] = batch.Job{
			Name: name,
			Preflight: []func() error{
				check,
				func() error { return pipeline.Confirm(runs[i]) },
				func() error { return pipeline.ReadSecrets(runs[i]) },
			},
			Run: func(ctx context.Context) error {
				c.progress("== %d/%d %s", i+1, len(names), name)
				defer func() { unlocks[i](); unlocks[i] = nil }()
				r, done, err := c.newBuildVMRun(name, yes, c.stderr, batchRunPrompter{p}, false)
				if err == nil {
					defer done()
					r.Ctx, r.Answers = ctx, answers
					results[i], err = c.provision(r, recipes[i])
				}
				if err != nil {
					_, _ = fmt.Fprintln(c.stderr, "werft:", err)
				}
				return err
			},
		}
	}
	if err := batch.Preflight(jobs); err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	outcomes := batch.Run(ctx, jobs, time.Now)
	err = batch.Err(outcomes, ctx.Err() != nil)
	c.writeBatchSummary(results, outcomes, err)
	if err != nil {
		return resultWritten{err}
	}
	return nil
}

// batchEntry is one build VM in the JSON summary of a batch.
type batchEntry struct {
	provisioned
	// Result is ready, failed or not_run.
	Result  string            `json:"result"`
	Seconds int               `json:"seconds"`
	Error   map[string]string `json:"error,omitempty"`
}

// writeBatchSummary prints a table, or under --json one document: the
// entries under "results" and, when the batch failed, the error document
// of every failed command under "error".
func (c *cli) writeBatchSummary(results []provisioned, outcomes []batch.Result, batchErr error) {
	entries := make([]batchEntry, len(results))
	var ready []string
	for i, o := range outcomes {
		e := batchEntry{provisioned: results[i], Result: "ready", Seconds: int(o.Took.Seconds())}
		switch {
		case !o.Ran:
			e.Result = "not_run"
		case o.Err != nil:
			e.Result = "failed"
			e.Error = errorDoc(o.Err)
		default:
			ready = append(ready, e.Domain)
		}
		entries[i] = e
	}
	doc := map[string]any{"results": entries}
	if batchErr != nil {
		doc["error"] = errorDoc(batchErr)
	}
	c.output(doc, func(w io.Writer) {
		tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
		_, _ = fmt.Fprintln(tw, "BUILD VM\tRESULT\tTIME\tLOG")
		for i, e := range entries {
			took := ""
			if e.Result != "not_run" {
				took = outcomes[i].Took.Round(time.Second).String()
			}
			_, _ = fmt.Fprintf(tw, "%s\t%s\t%s\t%s\n", e.BuildVM, e.Result, took, e.Log)
		}
		_ = tw.Flush()
		if len(ready) > 0 {
			_, _ = fmt.Fprintf(w, "new: %s\n", strings.Join(ready, ", "))
		}
	})
}

// provisionRecipe loads the recipe of build VM name: path, else the one
// config.toml names.
func provisionRecipe(cfg config.Config, name, path string) (*recipe.Recipe, error) {
	if path == "" {
		if path = cfg.RecipeFor(name); path == "" {
			return nil, failure.New(failure.Usage, "no recipe for %s: pass --recipe, or set recipe in %s", name, configPathHint())
		}
	}
	return recipe.Load(path, cfg.Families.Names())
}

// provisioned is the result of the provision of one build VM.
type provisioned struct {
	BuildVM string `json:"build_vm"`
	Domain  string `json:"domain"`
	Log     string `json:"log"`
}

// provision runs rec on the build VM of r, with its output on stderr and in
// a new log. The log ends with the failure, as stderr does.
func (c *cli) provision(r *pipeline.Run, rec *recipe.Recipe) (provisioned, error) {
	p := provisioned{BuildVM: r.BuildVM, Domain: r.Domain}
	dir, err := state.Root()
	if err != nil {
		return p, err
	}
	if err := os.MkdirAll(dir.Logs(), 0o700); err != nil {
		return p, failure.Wrap(failure.Failed, err, "create %s", dir.Logs())
	}
	p.Log = filepath.Join(dir.Logs(), fmt.Sprintf("provision-%s-%s.log", r.BuildVM, time.Now().UTC().Format("20060102-150405")))
	log, err := os.OpenFile(p.Log, os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0o600)
	if err != nil {
		return p, failure.Wrap(failure.Failed, err, "open %s", p.Log)
	}
	defer func() { _ = log.Close() }()

	plainLog := ansi.Strip(log)
	r.Out = io.MultiWriter(r.Out, plainLog)
	r.LogPath = p.Log
	r.PasswordSpec = passwordSpec(rec.GuestPassword, r.User, r.BuildVM)
	r.Printf("Provisioning %s with the recipe %s; log: %s", r.BuildVM, rec.Path, p.Log)
	err = pipeline.Execute(r, steps.FromRecipe(rec))
	p.Domain = r.Domain
	if err != nil {
		_, _ = fmt.Fprintf(plainLog, "werft: %v\n", err)
		return p, err
	}
	r.Printf("%s is ready", r.Domain)
	return p, nil
}

func (c *cli) cmdPrepare(args []string) error {
	fs := flag.NewFlagSet("prepare", flag.ContinueOnError)
	var yes bool
	fs.BoolVar(&yes, "yes", false, "retake an existing provision-base without asking")
	fs.BoolVar(&yes, "y", false, "short for --yes")
	recipePath := fs.String("recipe", "", "the recipe whose guest_password prepare uses; default: the recipe config.toml names for <name>")
	if err := c.parseFlags(fs, "prepare", args); err != nil {
		return err
	}
	name, err := buildVMArg(fs, "prepare")
	if err != nil {
		return err
	}
	path := *recipePath
	if path == "" {
		if path, err = configuredRecipe(name); err != nil {
			return err
		}
	}
	var spec secret.Spec
	if path == "" {
		c.progress("No recipe for %s, so no keyring item or pass entry for the guest password; it is asked for at the terminal", name)
	} else if spec, err = recipe.GuestPassword(path); err != nil {
		return err
	}
	dir, err := state.Root()
	if err != nil {
		return err
	}
	if err := ensureKey(dir); err != nil {
		return failure.Wrap(failure.Failed, err, "create the werft SSH key")
	}
	r, done, err := c.buildVMRun(name, yes, c.stderr)
	if err != nil {
		return err
	}
	defer done()
	r.PasswordSpec = passwordSpec(spec, r.User, name)
	if err := pipeline.Execute(r, steps.Prepare()); err != nil {
		return err
	}
	r.Printf("%s is prepared: werft provision %s", name, name)
	c.output(map[string]string{"domain": name, "reset_point": resetpoint.ProvisionBase}, func(w io.Writer) {
		_, _ = fmt.Fprintf(w, "%s is prepared\n", name)
	})
	return nil
}

// ensureKey creates the werft key under the global lock: two first prepares
// on different build VMs would otherwise write one key pair at once.
func ensureKey(dir state.Dir) error {
	lock, err := dir.LockGlobal()
	if err != nil {
		return err
	}
	defer func() { _ = lock.Release() }()
	return guestEnsureKey(dir.SSHKey())
}

func buildVMArg(fs *flag.FlagSet, command string) (string, error) {
	if err := flagsBeforeNames(fs, command, "<name>"); err != nil {
		return "", err
	}
	if fs.NArg() != 1 {
		return "", failure.New(failure.Usage, "%s takes one build VM name", command)
	}
	return fs.Arg(0), notResultImage(fs.Arg(0), command)
}

// buildVMArgs are the build VM names of a command that takes one or more.
func buildVMArgs(fs *flag.FlagSet, command string) ([]string, error) {
	if err := flagsBeforeNames(fs, command, "<name>..."); err != nil {
		return nil, err
	}
	if fs.NArg() == 0 {
		return nil, failure.New(failure.Usage, "%s takes one or more build VM names", command)
	}
	names := fs.Args()
	for i, name := range names {
		if err := notResultImage(name, command); err != nil {
			return nil, err
		}
		if slices.Contains(names[:i], name) {
			return nil, failure.New(failure.Usage, "%s is named twice", name)
		}
	}
	return names, nil
}

func notResultImage(name, command string) error {
	if base, ok := strings.CutSuffix(name, resetpoint.FullSuffix); ok {
		return failure.New(failure.Usage, "%s is a result image; %s its build VM, %s", name, command, base)
	}
	return nil
}

func configuredRecipe(name string) (string, error) {
	cfg, err := loadConfig()
	return cfg.RecipeFor(name), err
}

func loadConfig() (config.Config, error) {
	path, err := config.Path()
	if err != nil {
		return config.Config{}, err
	}
	cfg, err := config.Load(path)
	if err != nil {
		return config.Config{}, failure.Wrap(failure.Usage, err, "config")
	}
	return cfg, nil
}

func configPathHint() string {
	path, err := config.Path()
	if err != nil {
		return "config.toml"
	}
	return path
}

// passwordSpec fills in the prompt of the guest password.
func passwordSpec(spec secret.Spec, user, name string) secret.Spec {
	if spec.Prompt == "" {
		spec.Prompt = fmt.Sprintf("Password of %s in the VM %s, for its sudo", user, name)
	}
	return spec
}
