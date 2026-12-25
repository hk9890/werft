# 0009: werft drives the desktop of a lease from the host, through libvirt and the QEMU monitor

Screenshots, named keys and the pointer then work on every guest, with no tool in the image, also at
the login screen. An agent names a lease id, so it cannot reach a build VM.

libvirt has no call for a pointer, so werft sends `input-send-event` to the QEMU monitor. libvirt
marks the domain as tainted for it.

Only the guest knows its keyboard layout, so `werft type` asks the desktop session, through `gjs`,
which key types a character. This lookup is the one part that runs in the guest.

Rejected: a separate tool in the guest, because it needs an installation in each lease, and a
different input method for each desktop.
