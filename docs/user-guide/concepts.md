# Concepts

- **Build VM.** A libvirt domain that you install once by hand from vendor media, for example
  `ubuntu-26-04`. `werft provision` makes a second one from it, `ubuntu-26-04-full`, and
  `werft seal` deletes that one again. A lease never runs on a build VM.
- **Reset point.** A named, saved state of a shut-off build VM: disk and firmware variables
  together. A reset returns the build VM to exactly that state. If werft cannot save or restore
  both halves, the command fails. werft uses these labels:
  - `clean-install`: the untouched install. It is the default label of `snapshot` and `reset`.
  - `provision-base`: the install with SSH access. `werft prepare` takes it.
  - `clean`: the result on a `-full` build VM. A recipe takes it, and `seal` expects this label.
- **Stock image.** A sealed copy of one build VM reset point, named
  `<image>-<tier>-<YYYYMMDD>[-n]`. werft never changes it. A new seal makes a new version.
- **Tier.** The state a stock image comes from. `plain` is the vendor install with SSH access
  (`provision-base`). `full` is the state after your recipe (`clean` on the `-full` build VM).
- **Lease.** A disposable VM from a stock image and tier, with an owner, an SSH address and an
  expiry. Release destroys it. Nothing done inside a lease reaches the stock image.
- **Prepare.** Makes a fresh install ready for `provision`: SSH access, hostname, `provision-base`.
- **Provision.** Runs your [recipe](recipes.md) on a build VM and keeps the result as its `-full`
  build VM. The build VM itself goes back to its reset point.
- **Seal.** Makes a stock image from a reset point. It removes the identity of the build VM
  (machine-id, hostname, SSH host keys), so each lease gets its own. The seal of a `-full` build VM
  deletes that VM.

## What werft is not

- Not a cloud: it has no API server, no tenants and no quotas.
- Not multi-host: one workstation, one libvirt instance (`qemu:///system`).
- Not a CI farm: it does not schedule jobs, store artifacts, or report to a forge.
- Not a replacement for virt-manager: werft VMs stay visible in it, and manual VM work stays there.
- Not an image builder: you install each build VM by hand once, and werft takes over from there.
