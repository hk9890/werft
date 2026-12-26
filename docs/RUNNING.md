# Running

How an agent builds werft and drives it by hand to reproduce a bug or verify a change. For the
automated suites see [TESTING.md](TESTING.md); for the commands and their flags see
[user-guide/](user-guide/README.md) and `werft help <command>`.

Call the Skill tool with `run` for the generic launch-and-drive flow. **Local delta:** everything
below; where it conflicts with the `run` flow, this file wins.

## Build and launch

Build `./bin/werft` as [CODING.md, "Build and run from source"](CODING.md#build-and-run-from-source)
says, then check the build:

```sh
./bin/werft version
```

- Run `./bin/werft` from the repo root. A `werft` on `PATH` can be older or newer than the source,
  and it is not the build under test.
- `mise run werft -- <command>` builds from the current source, then runs it in your shell's
  directory. Its stdout is the same as that of `./bin/werft`; mise writes its own line to stderr.
- Add `--json` to parse a result: one JSON document on stdout, progress and logs on stderr.
- Read the exit code; `./bin/werft guide` ends with the codes and the error document.
- Pass `--yes` to every command that asks. Without a terminal, the command fails with
  `needs_confirmation`.
- Expect `secret_unavailable` from `provision` and `prepare` when a prompt-only secret needs the
  terminal. `--yes` does not stop that failure.

## What is safe on this host

The host is the user's workstation. Its build VMs are every domain not named `werft-test-*` (see
`werft list`), and they are the user's work.

- Run `list`, `memory`, `snapshots`, `images` without `--prune`, `guide`, `completion`, `help` and
  `version` at any time. They change nothing.
- `lease`, `leases`, `extend`, `release`, `reap` and `images --prune` first release the expired
  leases and the orphans of the state directory they run with (`Reap` in
  `internal/lease/reap.go`). With your real state directory they can release a lease of another
  agent that expired, and `images --prune` also deletes the user's old stock versions; run them with
  an isolated state directory ([Isolate config and state](#isolate-config-and-state)).
- Run `run`, `screenshot`, `click`, `key`, `type` and `reboot` only on a lease you took. They act on
  that lease alone and reap nothing, so they are safe with your real state directory.
- Run `start`, `stop`, `snapshot`, `reset`, `migrate`, `prepare`, `provision` and `seal` only on a
  domain named `werft-test-*`.
- Run a write command on a build VM only when the user is present and asked for that run.
- Do not run `provision` with a prompt-only secret yourself. It needs a real terminal, and the
  `!` mode of Claude Code has none.
- Give the user the full `provision` command for their own terminal. Put the flags before the
  name.
- Tell the user to mount the stick that the recipe's usb-passthrough step names before they run it.

## Get a scratch domain

werft has no command that creates a domain. Make one through `internal/livetest`:

1. Do the one-time image setup in [TESTING.md](TESTING.md), "Live test setup".
2. Write a throwaway `*_live_test.go` (build tag `live`) in `cmd/werft` that calls
   `livetest.NewGuest(t, h, "werft-test-<track>-<name>")` and drives the CLI with `werftJSON`,
   as `TestLifecycleLive` in `cmd/werft/lifecycle_live_test.go` does.
3. Run it alone, as [TESTING.md, "Test layers"](TESTING.md#test-layers) says.
4. Delete the file before you commit.

`NewGuest` removes the domain and its volumes when the test ends. Inspect the guest with
`Guest.Run` before the test ends. After a failure, read the console log of a kept domain, as
[MONITORING.md, "Live-test console logs"](MONITORING.md#live-test-console-logs) says.

## Isolate config and state

`seal` writes its stock images into the pool that `config.toml` names (default `werft`). Point a
scratch run at the `werft-test` pool and a throwaway state directory:

```sh
export XDG_CONFIG_HOME=$(mktemp -d) XDG_STATE_HOME=$(mktemp -d)
mkdir -p "$XDG_CONFIG_HOME/werft"
echo 'pool = "werft-test"' > "$XDG_CONFIG_HOME/werft/config.toml"
./bin/werft --json <command>
```

- Run the block in one Bash call; a later call has a fresh environment.
- Keep `export` on its own line. A worktree session of Claude Code refuses the prefix form
  `XDG_CONFIG_HOME=... ./bin/werft`. If it refuses the block too, put the block in a script in your
  scratchpad directory and run the script by its literal path.
- An isolated state directory has no stock image, and only `seal` adds one. To drive `lease`, `run` or
  `release`, seal the scratch domain and lease from it in one throwaway live test. Model:
  `TestLeaseLive` in `cmd/werft/lease_live_test.go`.

`isolate` in `cmd/werft/resetpoint_live_test.go` does the same inside a test.

- The real config is `~/.config/werft/config.toml`; read it, and leave it as the user wrote it.
- For a provision run without your own recipe, pass `--recipe examples/recipe.toml`.
