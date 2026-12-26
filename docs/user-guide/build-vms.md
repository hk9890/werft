# Build VMs

A build VM is a domain that you install once by hand from vendor media, for example with
virt-manager. Use the same login name in the VM as on the host.

```sh
werft list                                   # every VM: state, disk use, reset points, address
werft start ubuntu-26-04                     # headless; waits up to 60 s for the DHCP address
werft start --view ubuntu-26-04              # also opens virt-viewer (Shift+F11 fullscreen, Shift+F12 release cursor)
werft stop ubuntu-26-04                      # ACPI shutdown, waits up to 120 s
werft stop --force ubuntu-26-04              # forces the VM off at once
```

Flags go before the VM name. Without a terminal, a command that asks needs `--yes`.

`werft start` of a VM with an encrypted disk types the disk password once, when the recipe names a
keyring item or a `pass` entry for it. When every named source fails, it asks at the terminal; an
empty answer leaves the password to you at the VM console. Without a named source, `start` types
nothing. After the first `provision`, `start` also checks from time to time whether the VM answers
on SSH, and once more before it types: when you opened the disk yourself in a viewer window first,
it types nothing. A VM that refuses the werft key answers too. So does an SSH server that runs before
the disk is open, such as dropbear in the initramfs: when it refuses the werft key, werft types
nothing, and you open the disk yourself. A virt-viewer window from an earlier run gives a warning; a
virt-manager window does not. Type nothing in such a window while werft waits for the disk prompt.

## Reset points

A reset point holds disk and UEFI variables of a shut-off VM. The default label is
`clean-install`.

```sh
werft snapshot ubuntu-26-04                  # take clean-install
werft snapshot --replace ubuntu-26-04 mine   # retake the label mine; asks first
werft snapshots ubuntu-26-04                 # list them; also works while the VM runs
werft reset ubuntu-26-04 mine                # roll back; asks first
```

`snapshot` and `reset` refuse a running VM; stop it first. They also refuse these VMs, because a
reset point would miss a half:

- A VM with UEFI variables in raw format, as virt-manager can make it. Run
  [`werft migrate`](#migrate) once.
- A VM with a disk that is not qcow2. Convert the disk to qcow2; `werft migrate` refuses it too.

### Migrate

`werft migrate` converts the UEFI variables of a shut-off VM from raw format to qcow2. Run it once
per VM that has them in raw format; it asks first.

```sh
werft migrate ubuntu-26-04
```

The VM keeps its current state and has no reset point after. Take one with `werft prepare` or
`werft snapshot`.

## Provision

`werft provision` runs a [recipe](recipes.md) on a build VM and keeps the result as `<name>-full`.
The build VM then goes back to the reset point that the recipe starts from, which frees the disk
space of the run.

```sh
werft prepare ubuntu-26-04                   # once: werft key and your own key (user_key), hostname, provision-base
werft provision ubuntu-26-04                 # reset, run the recipe, clone to ubuntu-26-04-full
werft provision --recipe my.toml ubuntu-26-04
werft provision --key /media/$USER/BACKUP ubuntu-26-04  # the stick of usb-passthrough at another mount point
werft provision ubuntu-26-04 ubuntu-24-04 omarchy-4-0    # several build VMs, one after another
```

- `prepare` can wait for you: to install an SSH server in the VM, and to type the password of an
  encrypted disk. It says what to do.
- `provision` checks its inputs and asks every question before it reads a secret or changes
  anything. After that it needs you only when the recipe does, such as for a secret that is typed.
- werft removes a temporary change that a step makes in the VM, such as passwordless sudo or autologin,
  on success and on failure. A VM that is off or does not answer on SSH keeps the change; werft then
  prints a warning or fails, and says what is left.
- A build VM that you started after the clone step keeps its state. werft prints a warning, and the
  result is complete.
- A run that fails leaves the VM running and prints the SSH command and the path of the log.
- When the wait for SSH times out, the error ends with what the last `ssh` try printed, if it printed
  something. `Permission denied` there means that the VM refused the werft key.
- Each step line shows the time of day after the step number, in the log too.

With several build VMs, `provision`:

- Asks every question and reads every secret for all VMs before the first VM changes. Without
  `--yes`, a VM whose turn brings a new question, such as a VM you started since, fails and keeps
  its state.
- Reads each secret once and keeps it in memory for the whole batch; it stores it nowhere. Type a
  secret that the terminal asks for twice.
- Runs the VMs one at a time: a USB stick that the recipe hands over can be in one VM only. Each VM
  gets its own log.
- Goes on with the next VM after a VM fails. Ctrl-C stops the batch after the cleanup of the VM that
  runs.
- Prints a summary: the result, time and log of each VM, and the new `-full` VMs. The exit code is
  that of the failures when they all have the same kind and the batch was not interrupted, else 1.
- Takes `--key` with one build VM only: the stick comes back at its default mount point after each
  VM.

## Stock images

A stock image is a sealed copy of a reset point. [Leases](leases.md) start from it.

```sh
werft seal ubuntu-26-04 provision-base       # reset to provision-base, seal a copy as the plain tier; asks first
werft seal ubuntu-26-04-full clean           # reset to clean, seal a copy as the full tier of ubuntu-26-04, then delete ubuntu-26-04-full; asks first
werft images                                 # every stock version: image, tier, version, date
werft images --prune                         # delete the old versions that no lease uses; asks first
```

- `seal` resets the build VM, so the VM loses what it wrote since the label.
- After the seal of a `-full` build VM, `seal` deletes that VM with its reset points: the stock image
  holds the same disk. To use the result, take a lease with `--tier full`. To seal it again, run
  `werft provision` first. The VM stays when the seal fails, when you started the VM during the
  seal, and when its build VM does not exist, because `provision` could not make it again.
- `seal` needs a VM with one writable disk and UEFI firmware.
- `seal` removes every werft key from the image: the key of the
  [state directory](configuration.md#where-werft-keeps-state), and each key with the comment `werft`. It
  refuses when `id_ed25519.pub` in the state directory is missing, damaged or of another key, and
  says how to repair it.
- `seal` needs a guest with systemd 255 or later. `werft prepare` and the `detect-guest` step record
  the version, so `seal` can refuse an older guest before it changes anything. When a seal of a reset
  point without that record times out at the login, run `werft prepare <vm>`, or on a
  `-full` build VM `werft provision <vm>` with a `detect-guest` step, and seal again.
- At systemd 255, `seal` logs in over the network: the guest must get DHCP on a new MAC address and
  allow root login with a key. Its user must have the home `/home/<user>` and the primary group
  `<user>`.
- When the login of `seal` times out, the error ends with the last line that the last `ssh` try
  printed, if it printed one, such as `Permission denied (publickey).`.
- `images --prune` keeps the newest version of each image and tier, and every version a lease uses.

### Refresh both tiers

Run these in order after a change to the base. New leases take the newest version; old versions
stay until `werft images --prune`.

```sh
werft reset ubuntu-26-04 provision-base      # back to the base
werft start ubuntu-26-04                     # make the change in the guest, then:
werft stop ubuntu-26-04
werft snapshot --replace ubuntu-26-04 provision-base   # asks first
werft seal ubuntu-26-04 provision-base       # new plain version
werft provision ubuntu-26-04                 # new ubuntu-26-04-full with the reset point clean
werft seal ubuntu-26-04-full clean           # new full version; deletes ubuntu-26-04-full
```
