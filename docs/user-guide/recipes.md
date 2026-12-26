# Recipes

A recipe is a TOML file that lists the steps of `werft provision`. You own it and the files it
names. [examples/recipe.toml](../../examples/recipe.toml) is a small complete one.

Paths are relative to the recipe, and `~/` is your home directory. Pass a recipe with `--recipe`, or
name it in [`config.toml`](configuration.md#configtoml). Before any step runs, werft checks the keys,
the files and the order rules that [Steps](#steps) marks as checked. `upload` and `checks` copy regular
files only: werft refuses a symlink, and a `checks` directory without its script.

```toml
[guest_password]              # keyring item, else pass entry, else the prompt at the terminal
keyring = { service = "werft", username = "tester" }
pass = "werft/guest-password"

[secrets.passphrase]          # a named secret for run and pinentry
prompt = "GPG passphrase"

[[steps]]
type = "sudo-grant"           # one of the steps below
id = "sudo"                   # optional; the name undo uses, default the type
family = "ubuntu"             # optional; run only in this guest family (config.toml [families])
```

## Secrets

`[guest_password]` is the login password of the guest user, and the disk password of an encrypted
guest. Each `[secrets.<name>]` is a secret for the `run` and `pinentry` steps.

A secret comes from the first of these that gives a value:

1. `keyring`: the attributes of a keyring item
2. `pass`: the name of a `pass` entry
3. `prompt`: the question at the terminal

werft uses the first line of the item or entry.

- Put the guest password in the keyring. Every process of your user can already reach the VMs it
  unlocks.
- Give a secret that must never be stored, such as a GPG passphrase, only a `prompt`. Never put it
  in the keyring, in `pass` or in a file: werft cannot tell it from another secret. Such a recipe
  needs a person at the terminal.

## Steps

| Type | Keys | Does |
|---|---|---|
| `reset` | `label` (default `provision-base`) | Forces the VM off and rolls it back to a reset point |
| `boot` | | Starts the VM, and types the disk password once when its disk is encrypted |
| `viewer` | | Opens a viewer. It closes after a successful run and stays open after a failed one |
| `wait-ssh` | | Waits until SSH answers |
| `verify-guest-password` | | Checks the guest password with one `sudo` call |
| `detect-guest` | | Detects the [guest family](configuration.md#guest-families) with the `detect` probes of `config.toml`, none when no probe matches, and records the systemd version |
| `hostname` | | Sets the guest hostname to the VM name |
| `luks-mark` | | Records whether the root disk is encrypted |
| `autologin` | | Turns GDM autologin on until the cleanup, in a family with `autologin = "gdm"`. Does nothing in a family that logs its user in by itself, and fails with `unsupported` in a guest of no family or without GDM |
| `upload` | `files` | Empties the guest directory, and copies the werft helpers of `unlock-keyring` and `pinentry` and your files into it |
| `wait-session` | | Waits for the `session` process of the family. Fails with `unsupported` in a guest of no family or of a family without `session` |
| `unlock-keyring` | | Unlocks the default keyring with the guest password; needs `upload` |
| `sudo-grant` | | Grants passwordless sudo until the cleanup |
| `usb-passthrough` | `label` (required) | Hands the USB stick with this mount label to the guest until the cleanup. Leave the stick mounted on the host, with no program using it. `provision --key <mount>` names another mount point |
| `pinentry` | `secret` (required) | Answers GPG passphrase prompts in the guest with a secret until the cleanup; needs `upload` |
| `run` | `command` (required), `secret` | Runs a command in the guest directory, with the secret on stdin |
| `checks` | `dir` (required), `command` (default `run.sh`) | Copies a host directory into the guest and runs its script with `bash`. A script that fails gives `checks_failed` |
| `reboot` | | Powers off from inside the guest, boots it again and waits for SSH |
| `poweroff` | | Powers off from inside the guest |
| `clone` | | Replaces `<name>-full` with a copy of the shut-off VM; the steps after it act on the copy. Fails with `unsupported`, before any step runs, when the VM has a network disk |
| `generalize` | | Gives the clone its own machine-id, SSH host keys and hostname, and powers it off |
| `snapshot` | `label` (required) | Takes a reset point |
| `undo` | `step` (required) | Runs the cleanup of an earlier step now |

The cleanup of a step runs at the end of the run, also after a failure; only the `viewer` one waits
for a successful run. `undo` names an earlier `viewer`, `autologin`, `sudo-grant`,
`usb-passthrough` or `pinentry` step by its `id`.

After a run that succeeded, werft rolls the build VM back to the label of the last `reset` step before
`clone`. The build VM keeps its state when the clone has no reset point, and when a `family` key
makes it depend on the guest which `reset` step runs last.

Order rules that werft checks before any step runs:

- `family`, `autologin` and `wait-session` need a `detect-guest` step before them.
- A recipe has one `clone`.
- `generalize` needs a `clone` step before it.
- `undo` needs the step it names before it.

Order rules that werft does not check:

- `undo` every `sudo-grant`, `autologin`, `usb-passthrough` and `pinentry` step while the VM still
  runs, before `poweroff`. A cleanup needs a running VM. Without the `undo`, the clone holds the
  change, and the run fails at its end.
- `clone` needs the VM off: put `poweroff` before it.
- `unlock-keyring` and `pinentry` need an `upload` since the last boot. A boot or a `reboot` empties
  the guest directory.

Under classic sudo (Omarchy, Ubuntu 24.04) `sudo-grant` covers `sudo -v` too. Under sudo-rs (Ubuntu
26.04) `sudo -v` still asks.

A `checks` script must not exit with 255: `ssh` uses that code for a lost connection, so werft
reports `failed`.
