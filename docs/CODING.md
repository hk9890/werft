# Coding

What a change to werft needs in order to work. The package map is in
[OVERVIEW.md, "Structure"](OVERVIEW.md#structure); this file says which mechanism a change must use.

## Build and run from source

```sh
mise run build                  # bin/werft, with the version stamp of internal/build
mise run werft -- <command>     # build, then run in your shell's directory; version prints "dev"
```

- Keep a source run away from your locks, werft key and `config.toml` as
  [RUNNING.md, "Isolate config and state"](RUNNING.md#isolate-config-and-state) says.
- The gate before a PR is in [TESTING.md](TESTING.md#minimum-checks-before-opening-a-pr).

## Act only on test domains

- Run werft by hand only as [RUNNING.md, "What is safe on this host"](RUNNING.md#what-is-safe-on-this-host)
  allows.
- Keep every build-VM command acting only on the domain named on its command line, plus its
  `-full` clone (`buildVMRun` in `cmd/werft/adapters.go`, `resetpoint.FullSuffix`). No code path
  picks a build VM by itself.
- Keep every lease command acting only on domains with werft lease metadata (`Namespace` in
  `internal/lease/lease.go`). A lease command that picks leases by itself, such as `Reap` and
  `ReleaseOwner`, takes them from `scan` in `internal/lease/reap.go` and skips each lease whose
  metadata names another state directory (`ownership`).
- In live tests, create and remove domains as
  [TESTING.md, "Write a live test"](TESTING.md#write-a-live-test) says.
- Keep host code free of sudo. werft reaches `qemu:///system` as the user, through group
  `libvirt`; host tools in `internal/hostdev` run unprivileged.

## Where code goes

- **Commands**: `cmd/werft`, one file per command group, such as `lifecycle.go` for `list`, `start`
  and `stop`; the handler expression of [OVERVIEW.md](OVERVIEW.md#finding-things) lists them all.
  Flags, rendering and confirmation only; policy goes in `internal/`.
- **Real adapters**: build them only in `cmd/werft/main.go` and `cmd/werft/adapters.go`
  (`dialLibvirt`, `openSSH`, `hostSystem`). A command takes them from the fields of `cli`, and every
  other package takes the interfaces.
- **libvirt**: call it only through `virt.Hypervisor` (`internal/virt/virt.go`). For a new call,
  add the method to the interface, implement it in `internal/virt/libvirt/adapter.go` and in
  `internal/virttest/fake.go`. Code never runs `virsh`.
  Exception: live tests and `internal/livetest` call `libvirt.Adapter` for what no command needs,
  such as `UploadVolume`.
- **Domain XML**: read and edit it with the pure functions of `internal/domxml` (libvirtxml).
- **Guest**: reach it only through `guest.Shell` (`internal/guest/guest.go`). In a step, use
  `r.Exec`, `r.Output` and `r.Root`. For a quiet test whose exit status must stay apart from a
  dropped connection, use `guest.Holds(r.Shell.Run(...))` (model: `Autologin.Run` in
  `internal/steps/guest.go`); `r.Probe` gives false for both. Pass a secret on stdin with `guest.Line`, never as an
  argument.
- **Guest boot**: after a start, open the disk, find the address and wait for the login with
  `guestboot.Session` (`internal/guestboot/guestboot.go`). `pipeline.Run` embeds it.
  Exception: `lifecycle.WaitAddress` and `PrepareBoot` wait for a new DHCP lease also on a VM with a
  vsock CID, because the lease shows that the guest is up.
- **Errors**: create them with `failure.New` or `failure.Wrap` and a `failure.Kind`. `exitCodes`
  in `cmd/werft/cli.go` maps the kind to the exit code. A new kind needs an entry there and a row
  in the exit codes of `cmd/werft/guide.txt`.
- **Output**: write the result with `c.output(v, text)`, which prints `v` as JSON under `--json`
  and calls `text` otherwise. Send progress to stderr. `cli.run` reports errors; return them.
- **Confirmation**: call `c.confirm(yes, question)` before a destructive action, with `--yes` and
  `-y` flags (model: `cmdReset` in `cmd/werft/resetpoint.go`). Without a terminal it fails with
  `needs_confirmation`.
- **Locks**: take `LockDomain` from `state.Root()` before a command changes a build VM;
  `c.lockedHypervisor(name)` in `cmd/werft/resetpoint.go` does both. A held lock fails with
  `conflict`. Exception: `stop`, and a `start` that types no disk password, take no lock.
- **Stock catalog**: write `images.toml` only through `add` and `drop` in
  `internal/image/catalog.go`. They refuse a file with keys this werft does not know. A command that
  deletes or reverts before it writes the catalog calls `image.Writable` first, before any
  question or secret read (model: `Seal.Run` in `internal/image/seal.go`).
- **Recipes**: when a change makes an existing recipe fail to load or run differently:
  - Say in the PR body what a recipe owner must change.
  - Check `~/.config/werft/config.toml` and the recipes it names, on this machine and on other
    machines you know, for a follow-up they need.
  - Leave a PR in another repository to an agent there. You may start that agent; tell the user.
- **Generic values**: where a test, fixture or doc needs a stand-in for the owner's own setup,
  use the login `tester`, the stick label `KEYSTICK`, the `pass` entry `werft/guest-password` and
  URLs under `github.com/example/`, never the owner's real login, stick label, `pass` entry or
  private repositories: the repository is public. Links to werft's own repository and to
  published repositories, such as `hk9890/claude-dev-tools`, stay real.
- **Guest assets**: put the file in `internal/guest/assets/`, add a `//go:embed` variable in
  `assets.go`, and add it to `Helpers()` only when a built-in step or command runs it. A script
  that a recipe sources belongs to the recipe owner, who names it in `upload` `files`.
- **Guest families**: put behavior that differs per kind of guest, such as a detect probe, a
  session process or a login manager, in a field of `config.Family`
  (`internal/config/config.go`), with the value of the built-in family in `builtinFamilies`.
  Code reads the field from `Families` of `pipeline.Run`, `lease.Env` or `image.Env`, and never
  compares a family name.

## Add a command

1. Write `func (c *cli) cmdName(args []string) error` in the file of its group. Model: `cmdSnapshot`
   in `cmd/werft/resetpoint.go`.
2. Parse flags with `flag.NewFlagSet(name, flag.ContinueOnError)` and `c.parseFlags`, so `-h` and
   `--json` help work.
3. Return `failure.Usage` for wrong arguments.
4. Put the logic in an `internal/` package that takes a `virt.Hypervisor`.
5. Register the command in `commands` in `cmd/werft/cli.go` (`init`), with `name`, `args` and
   `summary`; `werft help` and `werft completion zsh` read it. A new placeholder in `args` needs
   an entry in `completers` (`cmd/werft/completion.go`).
6. Test it as [TESTING.md, "Write a unit test"](TESTING.md#write-a-unit-test) says.

## Add a provision step

1. Write the type in `internal/steps`: `guest.go` for work in the guest, `host.go` for the host,
   `boot.go` for power, `clone.go` for clone and snapshot. Model: `Hostname` in `guest.go`.
2. Implement `pipeline.Step` (`internal/pipeline/pipeline.go`). `Check` changes nothing: it
   validates, queues questions with `r.Ask` and declares secrets with `r.Declare`. `Run` does the
   work.
3. Implement `pipeline.Cleaner` when the step changes something to undo; `Cleanup` must be safe to
   run twice and after a half-done run. Model: `SudoGrant` in `guest.go`. Add `KeepOnFailure` to
   keep the change after a failed run (model: `Viewer` in `host.go`).
4. Add the step type and its keys to `params` in `internal/recipe/recipe.go`.
5. Map the type in `steps.FromRecipe` (`internal/steps/recipe.go`). A `prepare` step goes in the
   fixed list `steps.Prepare` (`internal/steps/prepare.go`).
6. Add a row to [user-guide/recipes.md, "Steps"](user-guide/recipes.md#steps), unless only `prepare`
   runs the step.
