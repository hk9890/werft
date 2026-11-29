# Configuration

werft works without a configuration file.

## config.toml

werft reads `~/.config/werft/config.toml`, or `$XDG_CONFIG_HOME/werft/config.toml`. A key that
werft does not know is an error.

```toml
pool = "werft"                   # storage pool of stock images and leases
memory_budget_mib = 4096         # host memory that leases leave free
recipe = "~/recipes/base.toml"   # the recipe of every build VM that [recipes] does not name

[recipes]
ubuntu-26-04 = "ubuntu.toml"     # the recipe of one build VM
```

The values of `pool` and `memory_budget_mib` above are the defaults; `recipe` has none. A relative
path is relative to the directory of `config.toml`. werft creates the pool in
`/var/lib/libvirt/images/<pool>/` when it first needs it.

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
| `XDG_CONFIG_HOME` | the directory that holds `werft/config.toml` |
| `XDG_STATE_HOME` | the directory that holds the state directory `werft/` |

## Where werft keeps state

libvirt holds the VMs, the reset points and the storage volumes. Everything else is in the state
directory, `~/.local/state/werft/` or `$XDG_STATE_HOME/werft/`:

| Path | Holds |
|---|---|
| `images.toml` | one record per stock version; no password |
| `leases/<id>/` | the key pair and the `ssh_config` of a lease; removed on release |
| `id_ed25519`, `ssh_config` | the werft key and the `ssh_config` for build VMs |
| `logs/` | one log per `provision` run |
| `evidence/` | the last screen of each lease that did not boot, the newest ones only |
| `locks/` | lock files |

A lease belongs to the state directory it was made with. `leases`, `extend`, `reap` and
`release --owner` leave the leases of another state directory alone; `release <id>` does not check.
