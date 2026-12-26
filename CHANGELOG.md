# Changelog

What changed in each release, written for whoever runs `werft`. This is the
history readable from a checkout with no network.

Each section is also the text of its release on the
[GitHub Releases](https://github.com/hk9890/werft/releases) page.

## v0.13.0

- **Action required: `max_vm_memory_mib` in config.toml replaces
  `memory_budget_mib`.** werft refuses a config.toml that still has the
  old key. The new key is the memory that all VMs together can have when
  a lease starts; the old one was the memory to leave free. Set the new
  key to the memory of the host less your old value, or remove the old
  key: the default limit stays the memory of the host less 4096 MiB. Make
  the change after the upgrade, because v0.12.1 refuses the new key.
- **Action required: a lease without `--memory` gets at most 4096 MiB.**
  Before, it got the memory of its stock image, such as 8 or 16 GiB. Pass
  `--memory` for more. A smaller image keeps its size.
- **Action required: `werft seal <x>-full clean` deletes the build VM
  `<x>-full` and its reset points after the seal, also with `--yes`.**
  The stock image holds the same disk; use it with
  `werft lease <x> --tier full`. For a new seal of the full tier, run
  `werft provision <x>` first. The VM stays when the seal fails, when
  you started the VM during the seal, and when the build VM `<x>` does
  not exist.
- **Action required: `werft provision` resets the build VM after a run
  that succeeded.** The build VM goes back to the reset point that the
  recipe starts from, which frees the disk space of the run. The result
  is in `<name>-full`. Before, the build VM kept the result too. A run
  that fails still keeps the state of the build VM.
- **Action required: `werft snapshot --replace` asks before it deletes a
  reset point that exists.** Without a terminal, such as in a script, it
  fails with `needs_confirmation` (exit 5): add `--yes`.
- **Action required: `werft --json list` gives the number of reset points
  as `reset_point_count`.** Before, the key was `reset_points`, which
  is now only the list of names in `werft --json snapshots`.
- **Action required: `werft migrate` exits 3 (`not_found`) when no
  storage pool lists the UEFI variables of the VM.** Before, it exited
  9 (`unsupported`).
- **Action required: `provision` and `prepare` refuse a symlink in the
  files that they copy to the VM, and a `checks` directory without its
  script.** They fail with `usage` before they change anything. Before,
  the run failed after the reset of the build VM. Name the real file in
  the recipe.
- **Action required: `provision` refuses to clone a build VM that has a
  network disk.** It fails with `unsupported` before any step runs.
  Before, it left that disk out of the `-full` build VM and said
  nothing. Remove the disk from the build VM.
- **Action required: werft types no disk password when an SSH server that
  runs before the disk is open refuses the werft key.** An example is
  dropbear in the initramfs of an encrypted VM. werft takes that answer
  for an open disk. This applies to `provision` and `start`, and to
  `lease` and `reboot` of a guest with systemd 255. Open the disk at the
  console, or remove that SSH server from the VM.
- **werft no longer types the disk password into the login screen of an
  encrypted VM.** When you open the disk yourself in a viewer window,
  `lease`, `reboot`, `provision` and `start` see that SSH answers, and
  type nothing. Before, `lease` and `reboot` never checked that, and
  `provision` and `start` took a VM that refused the werft key for a
  locked one. `lease --view` now tells you to type nothing in the window
  while werft waits for the disk prompt.
- **`werft seal` removes every werft key from the stock image.** Before,
  when the public half of the werft key was missing, damaged or of
  another key, or when the VM had a key of another state directory, the
  image kept a key and said nothing: each lease of it accepted that key.
  `seal` now stops when it cannot read the public half, and says how to
  repair it. To replace an image that you sealed before, seal it again,
  then delete the old version with `werft images --prune`.
- **`werft memory` shows who uses the memory of the host.** It lists the
  memory of the host, the limit of all VMs, what is free for new leases,
  and each VM that counts, with the owner and the expiry of a lease. It
  changes nothing. `werft guide` tells agents to look at it before a
  lease and to release a VM as soon as they no longer need it.
- **A lease records the agent session that took it.** It is `--session`,
  else `$CLAUDE_CODE_SESSION_ID`. `werft lease`, `leases` and `memory`
  show it, so another agent can ask the holder for the VM.
- **werft can start a program of yours when the memory limit refuses a
  lease.** Name it with `on_memory_pressure` in config.toml. It gets the
  refused request and the output of `werft --json memory` on stdin, and
  can ask the agents that hold VMs to release them. werft starts it at
  most once in 10 minutes and does not wait for it. The lease still fails
  with `no_capacity`.
- **`werft reboot` takes `-f` as the short form of `--force`.**
- **`provision` says why it could not log in.** When the wait for SSH
  times out, the error ends with the last line of ssh, such as
  `Permission denied (publickey).`, and it no longer blames the disk
  password when the VM refused the key. A lease of an encrypted VM that
  gets no address now names the disk password as a possible cause.
- **`stop` and `seal` report a libvirt error at once.** Before, they
  waited 2 minutes and said `timeout`. `stop` of a VM that libvirt
  forgets when it shuts down now succeeds. Before, it said `timeout` too.
- **A lease keeps the `dumpCore` setting of its stock image when its
  memory changes.** Before, `--memory` removed `dumpCore='off'`, so the
  memory of the VM could go into a core dump of the host.
- **The name of a `provision` log has the time in UTC.** Before, it had
  the local time.

## v0.12.1

- **`werft seal` says why it could not log in.** When the login times
  out, the error now ends with the last line of ssh, such as
  `Permission denied (publickey).`. Before, it said only that SSH did
  not answer. A seal of an encrypted build VM whose SSH server refused
  the key no longer blames the disk password.
- **A lease that SSH cannot reach over vsock names the cause.** The error
  now ends with a line such as `Failed to connect to vsock:5:22:
  Connection reset by peer`. Before, it ended with `proxy dialer did not
  pass back a connection`, whatever the cause was.

## v0.12.0

- **Action required: `werft prepare` refuses a build VM that can log its
  user in by itself in more ways: GDM timed login, a GDM `custom.conf`
  that werft cannot read, or an enabled display manager that is not
  GDM.** Before, `prepare` checked only GDM automatic login. Turn off
  timed login, or give a guest with another display manager a family
  without `autologin` in config.toml. `provision` fails with
  `unsupported` before it changes anything when a family with
  `autologin = "gdm"` has no GDM in the VM.
- **New commands use the VM of a lease: `werft run`, `screenshot`,
  `click`, `key`, `type` and `reboot`.** `werft run <id> '<command>'`
  runs one quoted command through the login shell, with the variables of
  the desktop session, and exits 11 (`command_failed`) when the command
  fails. `screenshot` saves the screen, or a `--region` of it, as a PNG
  file in the lease directory. `click` clicks at a pixel of the screen.
  `key` presses keys, and `type` types a text with the keyboard layout
  of the VM. These commands work from the host, so they also reach a
  login screen and a lock screen. `reboot` restarts the VM and returns
  when it accepts SSH again and, for a lease taken with `--desktop`, its
  desktop is back. It waits up to 5 minutes for what blocks a shutdown,
  such as a package installation; `--force` does not wait. It types the
  disk password of an encrypted image, and it starts a lease that is
  shut off. `werft guide` gives the rules and exit codes for agents.
- **Typing a character needs a desktop session with `gjs` and GTK 4 in
  the VM, and `click` needs a tablet input device.** `click` warns when
  the VM leaves vmport on, because the click can then land elsewhere.
  virt-manager sets both for a new VM.
- **`werft lease --desktop` turns off the screen lock when the desktop is
  idle.** A guest family sets the command in the new `keep_awake` key of
  config.toml. The built-in `ubuntu` family has one. Before, the screen
  of a desktop lease locked after some idle minutes.
- **`werft prepare` accepts an Ubuntu build VM without GDM, such as
  Ubuntu Server.** Before, it failed with `conflict` and told you to turn
  off an automatic login that did not exist.
- **`provision` keeps a `custom.conf` of GDM that is a link as it was.**
  Before, the automatic login of the run stayed on in the linked file.
- **Leases work after a host reboot.** werft starts a storage pool that
  the reboot left inactive, and sets a pool that it defines to start
  with the host. Before, `lease` failed with `conflict` until the next
  `seal`, and `release` left the disk of the lease behind.
- **A failed start of a lease removes only what it made.** Before, it
  could destroy another lease of the same name. When a destroy fails,
  `lease` and `seal` stop the cleanup. Before, they deleted the disk of
  a VM that could still run. When a release or a failed start leaves
  something behind, the message names the command that removes it.
- **A state directory whose path has a space or a `%` works.** Before,
  no login reached a lease there.
- **The screen that a lease saves when it does not boot shows the
  screen.** werft wakes the display first. Before, each saved screen
  showed only "Display output is not active.". The error says when the
  saved screen shows no picture, and it adds the last line of ssh, such
  as `Permission denied (publickey).`. An encrypted lease whose SSH
  server refused the key no longer blames the disk password.

## v0.11.0

- **Action required: werft has one built-in guest family, `ubuntu`. A
  recipe step with `family = "omarchy"` loads only when config.toml has
  a `[families.omarchy]` table.** Before, werft knew two fixed families,
  `ubuntu` and `omarchy`, and needed no config for them. To keep Omarchy
  guests working, add a `[families.omarchy]` table to config.toml with
  `detect = "[ -d /usr/share/omarchy ]"` and `session = "Hyprland"`. Add
  it after the upgrade: v0.10.0 refuses the unknown key `families`. A
  `[families.<name>]` table adds a family. `detect` is required: a
  shell test that werft runs in the guest, where exit 0 means this
  family. `session` is the process of the desktop session; empty means
  no desktop. With `autologin = "gdm"`, werft turns on GDM automatic
  login; empty means that the guest logs its user in by itself. A table
  named `ubuntu` replaces the built-in family. A guest that matches two
  probes is an error (`usage`). When werft cannot log in to run the
  probes, `detect-guest` and `seal` fail. An unknown family in a recipe
  gives an error that names the known families. The `werft prepare`
  message for a VM without an SSH server no longer gives the Omarchy
  command: it tells you to install and start an OpenSSH server and to
  allow port 22.
- **Action required: `werft lease --desktop` fails at once with
  `unsupported` (exit 9) on an image whose family has no desktop
  session.** This includes the images that you sealed as `omarchy`
  before this release, until config.toml has `[families.omarchy]` with
  `session = "Hyprland"`. werft does not change the records of these
  images. The built-in `ubuntu` family has a session. Before, `--desktop`
  worked on every image recorded as `ubuntu` or `omarchy`.
- **Action required: a guest that matches no `detect` probe has no
  family.** Before, every guest that was not Omarchy counted as
  `ubuntu`. Now `detect-guest` says that the VM matches no guest family,
  and the steps with a `family` key skip. The `autologin` and
  `wait-session` steps fail with `unsupported` (exit 9) and tell you to
  add `[families.<name>]` to config.toml. `lease --desktop` on such an
  image fails with `unsupported` too. `seal` records an empty family, so
  `werft images --json` can show `"family": ""`. Headless use works: a
  plain `lease`, and `provision` without desktop steps. If you used such
  a guest as `ubuntu`, add a `[families.<name>]` table whose probe
  matches it.
- **Action required: a recipe with an `autologin` or `wait-session` step
  needs a `detect-guest` step before it.** werft refuses the recipe with
  `usage` before any step runs. `wait-session` waits for the `session`
  process of the family. Before, these steps ran without `detect-guest`:
  `wait-session` waited for gnome-shell, and `autologin` always changed
  the GDM file.
- **Action required: the `upload` step no longer copies
  `wait-for-package-manager.sh` into the guest.** It copies the helpers
  of `unlock-keyring` and `pinentry`, and your own files. A `run`
  command that sources `./wait-for-package-manager.sh` fails. Before,
  `upload` copied this script with the other werft helpers. Put your own
  copy in the `files` list of the `upload` step, or wait with your own
  command, as the
  [example recipe](https://github.com/hk9890/werft/blob/v0.11.0/examples/recipe.toml)
  does.
- **Action required: `werft migrate` only converts the UEFI variables of
  a shut-off VM from raw format to qcow2.** The VM keeps its current
  state. werft no longer reads the reset points (labels) of the older
  tool `vm`: `migrate` does not import them, `werft snapshots` does not
  list them, and the RESET count of `werft list` does not count them.
  werft no longer deletes the NVRAM copies that `vm` left in the pool.
  `snapshots --json` has no `legacy` key, and `migrate --json` gives
  `domain` and `nvram`. Before, `migrate` reverted a VM of `vm` to one of
  its labels, kept it as a reset point, exported `clean-install` to the
  pool and deleted the other labels. If a VM still has reset points of
  `vm`, run `werft migrate` with v0.10.0 before the upgrade.
- **Action required: an error in config.toml stops `werft prepare` and
  `werft provision` with `usage` (exit 2), also with `--recipe`.**
  Before, these commands did not read config.toml with `--recipe`, so a
  broken config.toml did not stop them. Fix config.toml when they fail
  with a config error.
- **`werft provision` takes several build VMs in one run.** For example,
  `werft provision ubuntu-26-04 ubuntu-24-04` runs the recipe on each VM,
  one after the other, and keeps each result as `<name>-full`. Each VM
  gets its own log. When a VM fails, werft continues with the next VM.
  `--recipe` sets the recipe of every VM. One name works as before.
  Before the first VM changes, the batch checks every VM, asks the
  questions of every VM, and reads the secrets of every VM. It reads each
  secret one time for the whole batch, keeps it in memory only, and
  stores it nowhere. When werft asks for a secret at the terminal, you
  type it two times, and werft fails when the two answers are different.
  Without `--yes`, when a VM needs a question that the batch did not ask
  at the start, for example because the VM started since then, that VM
  fails with `conflict` and keeps its state. At the end, a table shows
  each VM with its result (`ready`, `failed` or `not_run`), its time and
  its log. With `--json`, the batch prints one document: `results`, a
  list of `{build_vm, domain, log, result, seconds, error?}`, and `error`
  when the batch failed. The exit code is that of the failed VMs when
  they all have the same kind; else it is 1. Ctrl-C stops the batch after
  the cleanup of the current VM; the VMs after it get `not_run`, and the
  exit code is 1. `--key` works with one build VM only, and a name given
  two times fails with `usage`. Shell completion completes more than one
  name.
- **Each step line of `werft provision` and `werft prepare` shows the
  time of day after the step number, also in the provision log.** For
  example: `[18/36] 14:03:12 usb-passthrough`. Before, a step line showed
  only the step number and the step name.
- **`user_key` in config.toml names your own private SSH key.** `prepare`
  adds its `.pub` file to `~/.ssh/authorized_keys` in the build VM, and
  the werft ssh_config offers it, so `ssh <vm>` works without werft. The
  default is `~/.ssh/id_ed25519`. `user_key = ""` adds no key of your
  own. `prepare` does not remove a key that it added before.
- **The `luks-mark` step writes a line that starts with "werft:" in the
  libvirt description of an encrypted VM.** Before, the line started
  with "vm:". werft still reads the old line, so reset points and clones
  that have it continue to work.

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
