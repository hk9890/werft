# Changelog

What changed in each release, written for whoever runs `werft`. This is the
history readable from a checkout with no network.

Each section is also the text of its release on the
[GitHub Releases](https://github.com/hk9890/werft/releases) page.

## v0.10.0

- **`werft --json help` describes the agent surface.** Each command has
  `agent`: whether an agent may run it. Each flag has `boolean` and
  `user_only`: whether it takes no value, and whether only the user may
  give it. A top-level `flags` list holds `--json`. The `werft` plugin of
  claude-dev-tools reads these, so a new command or flag no longer needs a
  new plugin. Before, the list of `werft --json help` gave only the name,
  arguments and summary of each command.
- **`werft start` types nothing into a disk that you opened yourself.** On
  an encrypted build VM after its first `werft provision`, `start` checks
  from time to time whether the VM answers on SSH, and once more before it
  types. When it does, `start` says
  that the disk was opened by hand and types nothing. A virt-viewer window
  from an earlier run gives a warning. Before, `start` timed out after
  180 s, or typed the disk password into the desktop. `werft provision`
  also checks once more before it types.
- **`werft seal` on a `-full` build VM names a step that works when the
  reset point records no systemd version.** It tells you to run
  `werft provision <name>` with a `detect-guest` step in the recipe. Before,
  it named `werft prepare`, which refuses a `-full` VM.
- **`werft snapshot` and `werft reset` on a VM whose disk is not qcow2 no
  longer tell you to run `werft migrate`.** They say that the disk cannot
  hold a reset point. Before, they named `werft migrate`, which refuses
  that disk too.

## v0.9.1

- **`werft lease --desktop` works on an image with systemd 255, such as
  Ubuntu 24.04.** The lease logs the user in to the desktop and unlocks
  the keyring, as on a later systemd. It prints a warning first: on these
  images werft sends the guest password over SSH to the IP address of the
  VM, and cannot check the SSH host key there. Before, `--desktop` failed
  at once with `unsupported`.

## v0.9.0

- **Action required: flags go before the VM name in `werft provision`,
  `prepare`, `seal`, `migrate`, `reset`, `snapshot`, `start` and
  `stop`.** Write `werft reset -y vm`, not `werft reset vm -y`. Before,
  werft read a flag after the name as a second name. Now the command fails
  with `usage` and says "flags go before the name".
- **`werft seal` and `werft lease` work on a guest with systemd 255, such
  as Ubuntu 24.04.** These guests have no SSH over vsock, so werft
  reaches a lease at its IP address. Before, seal refused such a guest. A
  stock image with systemd 255 needs this release to lease: the lease of
  v0.8.0 boots it, but SSH never answers and the lease ends with
  `timeout`.
- **`werft lease --desktop` of a systemd 255 image fails at once with
  `unsupported`.** It reads no recipe and no password first. Lease the
  image without `--desktop`, or take an image with systemd 256 or later.
- **Two leases of one stock image no longer share a machine ID and an IP
  address.** Before, this happened when the build VM had a regular file
  at `/var/lib/dbus/machine-id`. Seal the image again to get the fix.
- **`werft start` of a lease writes its current address to the lease
  `ssh_config`, also when the lease runs already.** `werft start` and
  `werft list` show the newest DHCP address of a VM. Before, they could
  show an old one.
- **The DATE column of `werft images` is in UTC, and its header says
  `DATE (UTC)`.** Before, it showed the local date, which could differ by
  a day from the date in the version name.
- **werft refuses to change an `images.toml` that a newer werft wrote.**
  `seal` and `images --prune` fail with `unsupported` before any question,
  password or revert, and name each key they do not know. Before, an older
  werft could drop the keys of a newer one.
- **After a restart of libvirtd, werft says that it lost the connection
  to libvirt.** Before, a step could say that the VM is not running.
  `poweroff` and `reset` now fail at once in this case, with no wait and
  no forced power-off.
- **`werft provision` with no terminal fails with one error before any
  question, keyring read or `pass` read.** The error lists each question
  that needs `--yes` and each secret that only a terminal gives.
- **`werft start` and `provision` of an encrypted (LUKS) VM skip the
  typing when the disk was opened by hand.** They also warn when a viewer
  of an earlier run is still open.
- **A USB stick that the host desktop mounted by itself counts as
  mounted.** Before, the mount step of the stick passthrough could fail
  when the automount came first.

## v0.8.0

- **`werft lease --desktop` gives a VM with its user logged in to the
  desktop and the login keyring unlocked.** An agent can then test a
  desktop app with no person at the host, and apps that store secrets ask
  for no keyring password. Without the flag, an Ubuntu lease stops at the
  login screen, as before.
- **A `--desktop` lease reads the guest password before it creates
  anything.** For
  an encrypted (LUKS) image it is the disk password, read once. Else it is
  the keyring item or `pass` entry that `guest_password` names in the
  recipe `config.toml` gives the image. Without one of them, and without
  a terminal, the lease fails with `secret_unavailable` and says what to
  unlock. The agent never sees the password.
- **With `--desktop`, `--for` is at least 30 minutes, and the lease takes
  up to 6 minutes more.** Give the lease call a timeout of at least 30
  minutes, as `werft guide` says. After a reboot, an Ubuntu VM logs the
  user in again but leaves the keyring locked.
- **With the `werft` Claude Code plugin, `werft lease --desktop` asks for
  permission until the plugin allows the flag.** The plugin release that
  allows it follows this release.

## v0.7.0

- **A secret in a recipe, `guest_password` included, can name a keyring
  item: `keyring = { service = "werft", username = "tester" }`.** werft reads the
  item with `secret-tool` first, then the `pass` entry, then asks at the
  terminal. Before, only `pass` and the terminal gave a secret. werft skips
  the keyring while its default collection, normally the login keyring, is
  locked, so it does not open an unlock dialog for it. To let leases of an
  encrypted (LUKS) image read the item, seal the image again with
  `guest_password.keyring` in its recipe.
- **werft stops `pass` and the keyring after 30 s.** Before, it waited
  without a limit, for example for a pinentry of the GPG key. Answer the
  pinentry within 30 s, else werft goes on as when `pass` cannot give the
  secret.
- **`werft start` of an encrypted (LUKS) build VM types the disk password
  at the console.** It reads the password from the keyring item or `pass`
  entry that `guest_password` names, in the recipe that `config.toml` names
  for the build VM. Before, you always typed the password at the console.
  When no recipe names a keyring item or `pass` entry, start boots and
  leaves the password to you, as before. When each source it names fails,
  start asks at the terminal. Press Enter alone to type the password at the
  console yourself. Press Ctrl-C to end start before the boot. Without a
  terminal, start then boots and leaves the password to you. With `--view`,
  the viewer opens after werft has typed the password.
- **`werft start` of an encrypted build VM can now fail.** It fails with
  `conflict` when another werft command works on the VM. It fails when werft
  cannot type the password; the VM then runs, and the error names the viewer
  command to type it yourself.

## v0.6.0

- **werft is open source under the MIT license, and mise installs it
  without a GitHub token.** Before, the repository was private, and mise
  needed a token with access to it. `go install
  github.com/hk9890/werft/cmd/werft@latest` works too.
- **Each release archive holds `LICENSE`, `THIRD_PARTY_LICENSES` and
  `README.md` next to the binary.** Before, it held the binary alone.
- **Each release is signed and has an SBOM and a build-provenance
  attestation.** You can verify an archive with `sha256sum`, `cosign` 3.x
  and `gh attestation verify`; the README shows the commands.
- **`examples/recipe.toml` is a provision recipe to start from.** It
  installs packages on an Ubuntu build VM and keeps the result as
  `<build VM>-full`.

## v0.5.0

- **`werft release --owner <owner>` releases every lease of one owner in
  one call.** With `--json` it prints the released leases as a list, `[]`
  when there is none. When one release fails, it still releases the others,
  exits 1, and names each lease that failed. An agent can give back all its
  leases at the end of its session this way.

## v0.4.0

- **`werft seal --recipe <file>` names the recipe that gives the disk
  password of an encrypted (LUKS) build VM.** Without the flag, seal uses
  the recipe `config.toml` names, else it asks at the terminal, as before.
- **`sudo -n -v` passes in a lease of a stock image sealed with this
  version.** Before, on an Omarchy lease it asked for a password, although
  other `sudo -n` commands ran. Seal the image again to get the fix.

## v0.3.1

- **werft waits longer before it types the disk password of an encrypted
  (LUKS) guest.** It types when the console has held still for 40 s.
  Before, it typed after 8 s, so on the first boot of a copied disk it
  could type into the firmware screen: `provision` then failed with no SSH
  answer while the console still asked for the password, and `seal` and
  `lease` could fail the same way. Each boot of an encrypted guest now
  takes about 30 s longer, and the prompt wait takes up to 3 minutes.
  `werft guide` now asks for a timeout of 20 minutes on a lease call.
- **`werft provision` lets `sudo -v` pass in the guest during the run.**
  Before, a recipe step that ran `sudo -v` stopped with "a terminal is
  required to read the password". Omarchy's update runs it. Ubuntu 26.04
  uses sudo-rs, where `sudo -v` still asks.
- **The example recipe `examples/setup/recipe.toml` runs `omarchy update`
  with `LANG=C.UTF-8`.** Before, the update failed on Omarchy in a
  migration that read a locale warning as its answer.

## v0.3.0

- **`werft images --prune` deletes old stock versions.** It keeps the
  newest version of each image and tier, and every version a lease uses.
  It asks first; `--yes` skips the question. Like `lease`, it first
  releases the expired leases. Before, no command deleted a stock version.
  A new seal never takes the name of a deleted version again.
- **`werft lease` takes `--memory`, `--cpus`, `--for` and `--stock`.**
  `--memory` (MiB, at least 256) and `--cpus` replace the size of the stock
  image. `--for` sets the lifetime, from 15m to 24h; the default stays 4h.
  `--stock <version>` leases that version instead of the newest; without
  `--tier` the lease takes the tier of that version. A `--tier` or image
  that does not match the version fails with exit 2.
- **`werft seal` and `werft lease` work with an encrypted (LUKS) disk.**
  Both type the disk password from `pass` at boot. `werft images` marks
  such a version with `"luks": true`. When the password store is locked,
  the lease fails with `secret_unavailable` and names the `pass` entry to
  unlock. The password never appears in output. This path has no live test
  on a real encrypted guest yet.
- **`werft leases` shows the state of each lease.** The table has a STATE
  column and the JSON a `state` field, such as `running` or `shut off`. A
  lease that is not running shows no address.
- **A lease that does not boot saves its last screen.** The error names the
  file under `~/.local/state/werft/evidence/`. werft keeps the 10 newest.
  A lease stopped by Ctrl-C saves none.
- **`werft seal` refuses a guest with systemd older than 256 before it
  copies a disk.** It fails with `unsupported` when the reset point records
  the systemd version, which `werft prepare` writes. For a reset point
  without that record, a login timeout now tells you to run
  `werft prepare <vm>` and take the reset point again. Before, `seal` copied
  the disk and then failed on the timeout.

## v0.2.0

- **`werft guide` prints how an agent leases a VM, uses it and gives it
  back.** The binary holds the text, so it matches the installed
  version. It gives the real wait of `werft lease` and asks for a 15-minute
  timeout or a background run. It shows how to run commands with ssh and
  `sudo -n`, and how to copy files with tar and scp. It shows a port
  forward that fails when the local port is taken, and how to start a
  server that keeps running after ssh returns. It also covers reboot and
  power off, the tools of the full tier, extend and release, and the exit
  codes. It shows how to find a lost lease by its `--owner`. `werft --json guide`
  prints `{"guide": "<text>"}`.
- **`werft completion zsh` prints a zsh completion script.** Load it with
  `source <(werft completion zsh)`. It completes the commands and their
  flags, build-VM names, reset points, images and lease ids. It does not
  offer lease VMs as build VMs.
- **`werft seal <x>-full clean` makes the full tier.** It writes the image
  version `<x>-full-<YYYYMMDD>` of image `<x>`, so
  `werft lease <x> --tier full` finds a stock image. Before, `seal` made only
  the plain tier and refused every `-full` build VM. `seal <x> provision-base`
  is unchanged.
- **`werft --json list` marks lease VMs.** Each entry has a `lease` field,
  `true` for a VM that a lease made.
- **JSON output writes `&`, `<` and `>` as they are.** Before, a VM name or
  other string with them came out as `\u0026`, `\u003c` and `\u003e`.
- **`werft help` starts every summary in one column.** Before, the summary of
  a command whose name and arguments are wider than the command column
  started further right. It now goes on the next line, indented.

## v0.1.0

- **First release.**
