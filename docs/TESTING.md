# Testing

## Test layers

| Layer | Location | Command | Runs in CI |
|-------|----------|---------|------------|
| Unit | `*_test.go` next to source | `mise run test` | yes |
| Live | `*_live_test.go`, build tag `live` | `mise run test:live` | no: GitHub runners have no KVM |

Run one test alone:

```sh
mise run test:live -- -run '^<TestName>$'   # a live test
mise run test -- -run '^<TestName>$'        # a unit test
```

Start a live test only through `mise run test:live`, which runs one at a time: two live runs on one
host remove each other's domains.

Both layers run with the race detector, which needs a C compiler (`gcc`) on the host.

A live test drives the real `qemu:///system`. It skips when the libvirt socket does not answer or
the test image is missing.

## Minimum checks before opening a PR

1. `mise run quality` passes. CI runs the same task, then `mise run vuln`.
2. If a change touches `internal/virt/` or anything a live test covers: `mise run quality:full`
   passes.

## Checks before a release

`mise run quality` passes on the commit that gets the tag. The live tests are not part of this gate.

## Live test setup

1. Put your user in group `libvirt`. Install `qemu-img` and `e2fsprogs`: `TestSealLive` reads the
   stock disk with `debugfs`.
2. Download the test image once, and check it against `SHA256SUMS` from the same directory:

   ```sh
   mkdir -p ~/.cache/werft/images && cd ~/.cache/werft/images
   curl -fLO https://cloud-images.ubuntu.com/minimal/releases/resolute/release/ubuntu-26.04-minimal-cloudimg-amd64.img
   curl -fLO https://cloud-images.ubuntu.com/minimal/releases/resolute/release/SHA256SUMS
   sha256sum -c --ignore-missing SHA256SUMS
   ```

   Set `WERFT_TEST_IMAGE` to use another UEFI cloud image.
3. For a test on systemd 255, download `ubuntu-24.04-minimal-cloudimg-amd64.img` the same way from
   `https://cloud-images.ubuntu.com/minimal/releases/noble/release/`. Set `WERFT_TEST_IMAGE_255`
   to use another image. `livetest.NewTCPGuest` skips the test when the image is missing.
4. Run `mise run test:live`.

What a run creates:

- The storage pool `werft-test` in `/var/lib/libvirt/images/werft-test/`. It stays with its base image
  and starts when the host boots.
- Domains, volumes and pools named `werft-test-*`. The run removes them.

How the upload and the cleanup work: `internal/livetest`.

After a killed run, the next run removes the domains of `livetest.NewGuest` and the pool
`werft-test-pool-reboot`. Leases and stock images stay, and a lease can still run. When no live test
runs, remove them by hand:

1. List the domains: `virsh -r -c qemu:///system list --all --name | grep '^werft-test-'`.
2. Stop each running one: `virsh -c qemu:///system destroy <domain>`.
3. Remove each: `virsh -c qemu:///system undefine --nvram --snapshots-metadata <domain>`.
4. Delete their volumes with steps 1 and 2 of the next list. Keep the base images.

To remove the pool:

1. List its volumes: `virsh -c qemu:///system vol-list werft-test`.
2. Delete each volume: `virsh -c qemu:///system vol-delete --pool werft-test <vol>`.
3. Stop the pool: `virsh -c qemu:///system pool-destroy werft-test`.
4. Remove it: `virsh -c qemu:///system pool-undefine werft-test`.

No test changes a build VM. `TestLifecycleLive` runs `werft list`, which reads every domain on the
host, build VMs included, and changes none.

## Debug a failing live test

- A boot that times out prints the last 60 lines of the guest serial console.
- `WERFT_TEST_KEEP=1` keeps the domain after a failure. Nobody can log in to it, because the test key
  is gone: read its console log, as
  [MONITORING.md, "Live-test console logs"](MONITORING.md#live-test-console-logs) says. The next run
  removes the domain.

## Write a unit test

- For a command, run it on `newLifecycleHost` in `cmd/werft/harness_test.go`. For a command that logs in
  to a build VM, use `newWiredHost` in `cmd/werft/wiring_test.go`.
- For a disk password, a secret store or a missing terminal, use the doubles in
  `internal/virttest/doubles.go`.
- For a provision step, use the fake world in `internal/steps/harness_test.go`.

## Write a live test

Build on `internal/livetest`; `internal/virt/libvirt/uefi_reset_live_test.go` is the model:

- Create the scratch domain with `livetest.NewGuest`, and remove other domains with
  `livetest.RemoveDomain`. Both refuse a name without the `werft-test-` prefix. `NewGuest`
  removes leftovers of an earlier run, and removes the domain and its volumes in `t.Cleanup`.
- Give each domain and volume the prefix of your track, so parallel tests do not collide.
- Before a test runs `werft lease`, set `leasePrefix` (`cmd/werft/lease.go`) to the prefix of
  its track, as `TestLeaseLive` does; the default `werft-` names no test domain.
- To make a lease expire, move `clock` (`cmd/werft/lease.go`) forward with `setClock`, as
  `leaseLifetime` in `cmd/werft/lease_live_test.go` does.
- Reach the guest with `Guest.Boot`, `Guest.Run` and `Guest.SSH`, as root over vsock. The guest is a
  cloud image without SSH host keys and network configuration; `vsockCredentials` in
  `internal/livetest/livetest.go` gives it both.
- For a systemd 255 guest, create the domain with `livetest.NewTCPGuest`. It has no vsock device, so
  these calls use the DHCP address. `Guest.Boot` boots twice: the guest reads the files of
  `tcpCredentials` only at the second boot.
- Call `Guest.Run` and `Guest.Boot` only from the test goroutine, not from a subtest: they fail
  the test they were made for.
- Add a control step that shows the effect you assert away is real.
