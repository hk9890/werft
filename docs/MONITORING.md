# Monitoring

werft has no metrics and no service. The evidence of a past run is in the provision log, the
state directory, libvirt, and the guest consoles. Where each file lives is in
[user-guide/configuration.md](user-guide/configuration.md#where-werft-keeps-state); this file says
how to read it.

Every command below only reads. A command that changes a domain follows
[RUNNING.md, "What is safe on this host"](RUNNING.md#what-is-safe-on-this-host).

## Provision log

`werft provision` writes one log per run (`cmdProvision` in `cmd/werft/provision.go`). `prepare`
writes no log: its output is stderr only.

- Get the path from the `log:` line of the error (`error.message` under `--json`); a successful run
  also returns it in the `log` field.
- List the logs, newest first: `ls -t ~/.local/state/werft/logs/` (`$XDG_STATE_HOME/werft/logs/`
  when that is set, see `state.Root`).
- The log is the stderr of the run as plain text: `ansi.Strip` removes the terminal escapes.
- A failed run ends with the line `werft: <error>`. Read the last lines first:
  `tail -n 40 <log>`.
- A failed `provision` or `prepare` leaves the domain running when it was running at the failure,
  and prints `<domain> is left running for inspection` with the SSH command (`Run.failed` in
  `internal/pipeline/pipeline.go`).

## State directory

- `locks/global.lock`, `locks/<domain>.lock` are `flock` files (`state.Dir.LockGlobal`,
  `state.Dir.LockDomain`). The file stays after a run; it says nothing. A held lock gives
  `another werft run works on <name>`. Find the holder with `lsof ~/.local/state/werft/locks/<name>.lock`.
- `images.toml` exists after the first `seal`; `werft images --json` reads it. `leases/<id>/`
  exists from `werft lease` until the release or the reap of the lease.
- `evidence/` holds the last screen of each lease that did not boot; see
  [Lease boot evidence](#lease-boot-evidence).

## Domain state, reset points, addresses

Use `werft` first; it reads and changes nothing:

```
werft list --json              # every domain: state, disk use, reset points, address, lease VM or not
werft snapshots <name> --json  # reset points
```

Use `virsh -r` (read-only connection) for what `werft` does not show:

```
virsh -r -c qemu:///system domstate <domain> --reason
virsh -r -c qemu:///system dumpxml <domain>          # disks, NVRAM, vsock CID, description (LUKS marker, systemd line), lease metadata
virsh -r -c qemu:///system snapshot-list <domain>
virsh -r -c qemu:///system snapshot-dumpxml <domain> <label>   # the definition a reset point holds
virsh -r -c qemu:///system net-dhcp-leases default
virsh -r -c qemu:///system vol-list <pool>
```

`seal` reads the systemd line (`werft: the guest has systemd <N>`) from the definition in the
reset point, not from the live definition. When `seal` refuses a guest with `unsupported` because
of its systemd version, read that line with `snapshot-dumpxml`.

## Live-test console logs

Each live-test guest writes its serial console to the volume `<domain>-console.log` in pool
`werft-test` (`Guest.ConsoleVolume` in `internal/livetest/livetest.go`). The test deletes it on
success. Keep it after a failure with `WERFT_TEST_KEEP=1` ([TESTING.md](TESTING.md)).

Read it through the pool, with no root:

```
virsh -c qemu:///system pool-refresh werft-test
virsh -c qemu:///system vol-download --pool werft-test <domain>-console.log /tmp/<domain>-console.log
```

Use these only on pool `werft-test` and domains named `werft-test-*`.

A lease writes its console to no file, also when its stock image does: in `domxml.Lease`, a serial
or console device with a file source gets a pty, and every `<log>` goes. Watch the console of a running lease with
`virsh -c qemu:///system console <lease domain>`; type nothing into it.

## Lease boot evidence

A lease that started but did not boot (no address, no SSH answer, SIGINT) is released at once.
When the lease failed by itself, werft saves the screen of the domain before the release
(`lease.saveScreen` in `internal/lease/evidence.go`).

- A lease that does not come back from `werft reboot` gets its screen saved the same way, and stays:
  release it after you looked at it.
- Get the path from the error: `its last screen is in <path>` (`error.message` under `--json`).
  When the screenshot failed, the error says `no last screen saved:` and why.
- Before the screenshot, werft tries to press Left Shift, and waits `lease.WakePause` when the key
  went through: a login screen turns its display off after its idle delay, 300 s in GNOME, which the
  boot waits can pass.
- When the error adds `and it shows no picture`, the display stayed off or black. The file is
  black, or shows only a gray QEMU placeholder line, such as `Display output is not active.`.
- When the last ssh try of a timed-out SSH wait wrote to stderr, the error ends with
  `the last ssh try said:` and that line. `Permission denied (publickey).` means that the guest
  answered and refused the lease key.
- The file name starts with the UTC time. List the screens, newest first:
  `ls -r ~/.local/state/werft/evidence/`.
- werft keeps only the newest files (`lease.KeepEvidence`). Copy a file elsewhere to keep it.
- A lease that failed before its domain started has no screen, and its error names none.
- A lease stopped by SIGINT (Ctrl-C) has no screen, and its error names none.

## libvirt domain logs

`/var/log/libvirt/qemu/<domain>.log` holds the QEMU command line and QEMU errors. The files are
`0600 root`, and no agent uses sudo. Ask the user to run
`sudo tail -n 50 /var/log/libvirt/qemu/<domain>.log` and paste the output.
