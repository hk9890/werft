# Configuration

werft works without a configuration file.

## config.toml

werft reads `~/.config/werft/config.toml`, or `$XDG_CONFIG_HOME/werft/config.toml`. A key that
werft does not know is an error.

```toml
pool = "werft"                   # storage pool of stock images and leases
max_vm_memory_mib = 24576        # memory that all VMs together can have when a lease starts
on_memory_pressure = "~/bin/ask" # your program that werft starts when that limit refuses a lease
recipe = "~/recipes/base.toml"   # the recipe of every build VM that [recipes] does not name
user_key = "~/.ssh/id_ed25519"   # your own key that prepare puts in build VMs; "" for none

[recipes]
ubuntu-26-04 = "ubuntu.toml"     # the recipe of one build VM

[families.omarchy]               # a guest family besides the built-in ubuntu
detect = "[ -d /usr/share/omarchy ]"
session = "Hyprland"
```

The values of `pool` and `user_key` above are the defaults; `recipe` and `on_memory_pressure` have
none.
A relative path is relative to the directory of `config.toml`. werft creates the pool in
`/var/lib/libvirt/images/<pool>/` when it first needs it, and sets libvirt to start it when the
host boots. When the pool is not active, a werft command that needs it starts it.

`max_vm_memory_mib` limits `werft lease` only: `werft start` and other tools can start a VM above
it, and that VM then counts for the next lease. Without the key, the limit is the memory of the host
less 4096 MiB. The limit is never more than the memory of the host.

`user_key` is the private half of your own SSH key. `prepare` adds its `.pub` file to
`~/.ssh/authorized_keys` in the build VM, so `ssh <vm>` works without werft. When the `.pub` file
does not exist, `prepare` adds only the werft key. `prepare` does not remove a key that it added
before: when you change `user_key`, remove the old key from the VM yourself.

## Memory pressure

`on_memory_pressure` names a program of yours, for example one that asks agents to release their VMs.
`werft lease` starts it when it refuses a lease because of `max_vm_memory_mib`. The lease still fails
with `no_capacity` at once: werft does not wait for the program.

The program gets one JSON document on stdin. `request` is the refused lease, and `memory` is the
document of `werft --json memory`:

```json
{
  "request": {"image": "ubuntu-26-04", "tier": "plain", "memory_mib": 4096, "owner": "agent-b", "session": "s-2"},
  "memory": {
    "host": {"total_mib": 32768, "available_mib": 8192, "swap_total_mib": 2048, "swap_free_mib": 1024},
    "limit_mib": 24576, "used_mib": 22528, "free_mib": 2048,
    "vms": [
      {"domain": "werft-ubuntu-26-04-plain-abc123", "state": "running", "memory_mib": 4096, "id": "abc123",
       "owner": "agent-a", "session": "s-1", "created": "2026-11-03T10:00:00Z", "expiry": "2026-11-03T14:00:00Z"},
      {"domain": "build", "state": "running", "memory_mib": 18432}
    ]
  }
}
```

- The value is a path without arguments. A name alone is a file next to `config.toml`, not a command
  from `PATH`.
- werft starts the program at most once in 10 minutes. The program can run longer, so a second one can
  start beside it.
- werft does not start it for a full storage pool, or for a lease larger than the limit: a release
  helps neither.
- A VM that is no lease has no `id`, `owner` and `session`. A lease without a known session has no
  `session`. The refused session can have a VM in the list itself.
- The program runs in `/` with the environment of the refused `werft lease`. Take the session from the
  document, not from `CLAUDE_CODE_SESSION_ID`.
- When the program does not start, `werft lease` prints a warning, and the next refusal tries again.
  What the program prints goes to `logs/memory-pressure.log` in the
  [state directory](#where-werft-keeps-state).

## Guest families

A guest family tells werft how to log the user in to the desktop of a guest. `detect-guest` and
`seal` find the family of a guest, and the `family` key of a recipe step names one. werft has one
built-in family. It is the same as this table:

```toml
[families.ubuntu]
detect = "grep -qx 'ID=ubuntu' /etc/os-release"   # shell test in the guest; exit 0 = this family
session = "gnome-shell"                            # process of the user's desktop session; "" = no desktop
autologin = "gdm"                                  # "gdm" or "": the guest logs its user in by itself
keep_awake = "gsettings set org.gnome.desktop.session idle-delay 0"
```

- `detect` is required. werft runs it in the guest: as the guest user in `detect-guest`, and as
  root in `seal`. Write a probe that gives the same result for both, so no `~`, `$HOME` or user
  `PATH`.
- `session` is the process that shows that the user's desktop session runs. Without it,
  `wait-session` and `lease --desktop` fail with `unsupported`.
- `autologin = "gdm"` makes the `autologin` step turn on GDM automatic login. Without it, the guest logs its user in by itself, and `autologin` does
  nothing. On a guest of the family without GDM, such as Ubuntu Server, `autologin` and
  `lease --desktop` fail with `unsupported`.
- `keep_awake` is a shell command that stops the screen from locking or going blank. `lease --desktop`
  runs it once in the desktop session of the guest user. Without it, werft changes nothing.
- A `[families.<name>]` table adds a family. A table with the name `ubuntu` replaces the built-in
  family.
- A guest that matches no `detect` probe has no family: the steps with a `family` key skip, and
  `autologin`, `wait-session` and `lease --desktop` fail with `unsupported`.
- A guest that matches two probes is an error. Make the probes exclusive.

## Passwords

`[guest_password]` in a [recipe](recipes.md#secrets) says where the guest password comes from. It is
also the disk password of an encrypted guest.

| Command | Which recipe |
|---|---|
| `prepare`, `provision` | `--recipe`, else the one `config.toml` gives the build VM |
| `seal` of an encrypted build VM | `--recipe`, else the one `config.toml` gives the image |
| `start` of an encrypted VM | the one `config.toml` gives the image |
| `lease` of an encrypted image | none: the stock image records the keyring item and the `pass` entry at the seal |
| `lease --desktop` of another image | the one `config.toml` gives the image |

The image is the name of the build VM without `-full`. `start` of a lease VM reads only the top-level
`recipe`, because `[recipes]` does not name lease VMs. To let an agent lease an encrypted image, name
a keyring item or a `pass` entry before you seal it.

werft types a disk password with the keys of a US keyboard, so it refuses a password with another
character. It reads the keyring only when it is unlocked.

## Environment variables

| Variable | Use |
|---|---|
| `WERFT_OWNER` | the owner of a lease without `--owner` |
| `CLAUDE_CODE_SESSION_ID` | the session of a lease without `--session`; Claude Code sets it |
| `XDG_CONFIG_HOME` | the directory that holds `werft/config.toml` |
| `XDG_STATE_HOME` | the directory that holds the state directory `werft/` |

## Where werft keeps state

libvirt holds the VMs, the reset points and the storage volumes. Everything else is in the state
directory, `~/.local/state/werft/` or `$XDG_STATE_HOME/werft/`:

| Path | Holds |
|---|---|
| `images.toml` | one record per stock version; no password |
| `leases/<id>/` | the key pair, the `ssh_config`, the screenshots and, with `--desktop`, the `desktop` marker of a lease; removed on release |
| `id_ed25519`, `ssh_config` | the werft key and the `ssh_config` for build VMs |
| `logs/` | one log per `provision` run, and `memory-pressure.log`, the output of the last [`on_memory_pressure`](#memory-pressure) program |
| `memory-pressure.json` | the last document that `on_memory_pressure` got; its time says when the program started |
| `evidence/` | the last screen of each lease that did not boot or come back from a reboot, the newest ones only |
| `locks/` | lock files |

A lease belongs to the state directory it was made with. `leases`, `extend`, `reap` and
`release --owner` leave the leases of another state directory alone; `release <id>` does not check.
