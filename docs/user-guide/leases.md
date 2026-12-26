# Leases

A lease is a disposable VM on a thin overlay of a [stock image](build-vms.md#stock-images).

```sh
werft images                                 # which images and tiers exist
werft lease ubuntu-26-04                     # boot a plain lease; returns when SSH answers
werft lease ubuntu-26-04 --tier full         # boot a lease of the full tier
werft run <id> 'uname -a'                    # run one command in the VM
ssh -F ~/.local/state/werft/leases/<id>/ssh_config <id>
werft release <id>                           # destroy the VM, its disk and its key
```

`werft lease` prints the lease id and a ready `ssh` command. A lease that fails to boot is released
before the command ends. When the last screen of the VM was saved, the error names the file, and
says when the screen shows no picture. When the wait for SSH times out, the error ends with the
last line that the last `ssh` try printed, if it printed one, such as
`Permission denied (publickey).`.

Point an agent at `werft guide`. In Claude Code, the `werft` plugin of the
[claude-dev-tools](https://github.com/hk9890/claude-dev-tools) marketplace loads the guide, so a
request such as "get a VM" leads to werft. When the session ends, the plugin releases the leases
of that session.

## Choose the VM

```sh
werft lease ubuntu-26-04 --memory 8192 --cpus 4 --for 2h       # memory in MiB, vCPUs, lifetime
werft lease ubuntu-26-04 --stock ubuntu-26-04-plain-20261102   # an older stock version
werft lease ubuntu-26-04 --owner agent-7                       # label the lease
```

- Without `--memory` (MiB, at least 256), the lease has the memory of its stock image, but at most
  4096 MiB. An image whose definition has NUMA cells or a `maxMemory` keeps its memory.
- Without `--cpus`, the lease has the vCPUs of its stock image.
- Without `--stock`, the lease takes the newest version of the image and tier. The version you name
  must be of that image. Without `--tier`, the lease takes the tier of that version.
- The owner is `--owner`, else `$WERFT_OWNER`, else `$USER`. It is a label: `werft release <id>`
  does not check it.
- The session is `--session`, else `$CLAUDE_CODE_SESSION_ID`, which Claude Code sets. It names the
  agent that has the lease, so another agent can ask that agent for the VM. werft sends no message.

## Desktop

A lease runs headless: the guest desktop runs, but no window opens on the host.

- `--view` opens a `virt-viewer` window.
- `--desktop` logs the user in to the desktop and unlocks the login keyring with the guest
  password. Without it, an Ubuntu lease stops at the login screen. It works on an image whose
  [guest family](configuration.md#guest-families) names a desktop session, such as the built-in
  `ubuntu`, and needs a lifetime of at least 30 minutes. On another image it fails with
  `unsupported`, and so it does on an image of a family with `autologin = "gdm"` that has no GDM,
  such as Ubuntu Server.
- With `--desktop`, the screen of an Ubuntu lease does not lock or go blank when nobody uses it. For
  another guest family, set [`keep_awake`](configuration.md#guest-families).
- On a guest with systemd 255, such as Ubuntu 24.04, `--desktop` prints a warning and goes on: the
  password goes to a network address whose SSH host key werft cannot check.

[Configuration, "Passwords"](configuration.md#passwords) says where the guest password comes from.

## Use the VM

```sh
werft run <id> 'ls -l'                           # one quoted command, in the desktop session when there is one
werft screenshot <id>                            # save the screen as a PNG file and print its path
werft click <id> 640 360                         # click at a pixel of the screen
werft key <id> ctrl+shift+t                      # press keys
werft type <id> 'hello world'                    # type a text
werft reboot <id>                                # restart the VM; returns when it is back
```

- `werft guide` gives the exit codes and the rules an agent follows with these commands.
- `screenshot`, `click`, and `key` with a named key work from the host, so they also reach a login
  screen, a lock screen, and the boot screen while `reboot` runs.
- Screenshots are in the lease directory. `release` removes them with the lease.
- `type`, and `key` with a character, need a desktop session with `gjs` and GTK 4 in the VM. They
  reach a lock screen, but not a login screen or a boot screen.
- `click` needs a tablet input device in the VM. It warns when the VM leaves vmport on, because the
  click can land elsewhere; `<vmport state='off'/>` turns it off. virt-manager sets both for a new VM.
- `reboot` also starts a lease that is shut off. For an encrypted image, it types the disk password as
  `lease` does.

## Encrypted images

A lease of an image with a LUKS disk boots like any other: werft types the disk password at the
boot console, once. It reads the password from the keyring item or the `pass` entry that the seal
recorded, else at the terminal. Without a terminal, such as for an agent, the keyring or the GPG
agent must be unlocked, else the lease fails with `secret_unavailable`.

With `--view`, type nothing in the viewer window while werft waits for the disk prompt. When you opened
the disk there first, werft sees that the VM answers on SSH and types nothing. The same holds for a
window that is still open when you run `werft reboot`: werft warns about a virt-viewer window.

An SSH server that runs before the disk is open, such as dropbear in the initramfs, looks like an open
disk to werft when it refuses the key of the lease. werft then types nothing, and the lease fails
unless somebody opens the disk at the console. Do not seal an image with such a server.

## Lifetime

```sh
werft leases                                 # id, owner, image, tier, state, address, expiry, session
werft extend <id> --for 1h                   # move the expiry by 1h (default 4h)
werft release --owner agent-7                # release every lease of that owner
werft reap                                   # release expired leases and orphans now
```

- A lease expires 4 hours after it starts, or after `--for` (15m to 24h). `werft extend` can go
  past 24 hours.
- No timer destroys an expired lease. `lease`, `leases`, `extend`, `release`, `reap` and
  `images --prune` first release the expired leases and the orphans of their
  [state directory](configuration.md#where-werft-keeps-state). An orphan is a lease VM without its
  lease directory, or the reverse.
- A second release of the same id succeeds.
- A lease that does not run has no address. `werft start` of a lease VM writes its new address to
  the lease `ssh_config`. The file keeps the old address when you start the VM in another tool, or
  when the VM takes no new DHCP address within 60 seconds. Run `werft start` of the running VM again
  to repair it.

## Capacity

Leases run in parallel. `werft lease` fails with `no_capacity` (exit code 6) in two cases:

- The memory of the running VMs, of every lease and of the new lease together is more than
  [`max_vm_memory_mib`](configuration.md#configtoml). A VM counts with its full configured memory.
- The storage pool has less than 1 GiB free.

When the memory limit refuses a lease, werft can start
[a program of yours](configuration.md#memory-pressure) that asks for memory back.

`werft memory` shows the memory of the host, the limit, what is free for new leases, and each VM that
counts for the limit, with the owner, the expiry and the session of a lease. It changes nothing, so an expired
lease is in the list until `werft reap` or the next lease command releases it. The list also has the
leases of other [state directories](configuration.md#where-werft-keeps-state): only a werft run with
that state directory reaps them.

## Access and trust

werft gives an agent no access that you do not already have. An agent runs as you on the host.

- werft runs as you, through group `libvirt` on `qemu:///system`. That group is root-equivalent on
  the host.
- A `full` lease holds the secrets of the installed user: GPG keys, password store, keyrings,
  tokens. This is intended. Seal removes no secrets, and release destroys them with the lease.
- The login user of a lease is the user of its image, with passwordless sudo.
- A lease keeps the network of its build VM, such as the default NAT network of libvirt. There it
  reaches the internet, the host and the LAN.
