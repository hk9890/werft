# shellcheck shell=sh
# Seals the copy of a build VM into a stock image, as root. $1 is the image's
# own user, $2 the werft key prepare installed for it, as "<type> <base64>",
# or empty. It removes every werft key of that user, and the identity of the build VM, so each lease gets its
# own: the machine-id, the hostname and the SSH host keys. An empty
# machine-id makes systemd take a new one at the next boot. A regular D-Bus
# machine-id file would win over the machine-id credential of a lease, so it
# becomes a link. A static hostname would override the hostname credential of
# a lease.
# A guest without host keys accepts a vsock connection and closes it at once,
# so sshd makes them before it starts: in the vsock instances of
# systemd-ssh-generator, and through a oneshot for the TCP units.
# It prints the systemd version first, before it changes anything. Last,
# it powers the guest off by itself, after the SSH session ends: a new SSH
# login would start an sshd that makes new host keys, and every lease of
# the image would share them.
set -e
home=$(getent passwd "$1" | cut -d: -f6)
[ -n "$home" ] || { echo "the guest has no user $1" >&2; exit 1; }
systemctl --version | sed -n '1s/^systemd \([0-9]*\).*/\1/p'

: >/etc/machine-id
if [ -f /var/lib/dbus/machine-id ] && [ ! -L /var/lib/dbus/machine-id ]; then
	ln -sf /etc/machine-id /var/lib/dbus/machine-id
fi
rm -f /etc/hostname /etc/ssh/ssh_host_*

keys=$home/.ssh/authorized_keys
if [ -f "$keys" ]; then
	# Every key that werft makes has the comment werft, also one of another
	# state directory. $2 finds the key when its comment is gone.
	grep -vE '^[^ ]+ [^ ]+ werft *$' "$keys" >"$keys.werft" || true
	if [ -n "$2" ]; then grep -vF "$2" "$keys.werft"; else cat "$keys.werft"; fi >"$keys" || true
	rm -f "$keys.werft"
fi

units=/etc/systemd/system
mkdir -p "$units/sshd-vsock@.service.d"
printf '[Service]\nExecStartPre=/usr/bin/ssh-keygen -A\n' >"$units/sshd-vsock@.service.d/werft-host-keys.conf"
printf '[Unit]\nDescription=SSH host keys of a werft stock image\n[Service]\nType=oneshot\nExecStart=/usr/bin/ssh-keygen -A\n' >"$units/werft-ssh-host-keys.service"
for unit in ssh sshd; do
	mkdir -p "$units/$unit.service.d"
	printf '[Unit]\nWants=werft-ssh-host-keys.service\nAfter=werft-ssh-host-keys.service\n' >"$units/$unit.service.d/werft-host-keys.conf"
done

# verifypw=any lets sudo -v pass too: classic sudo asks there while any rule
# of the user, such as the one of group wheel, asks. sudo-rs ignores it.
printf '%s ALL=(ALL) NOPASSWD: ALL\nDefaults:%s verifypw=any\n' "$1" "$1" >/etc/sudoers.d/werft
chmod 0440 /etc/sudoers.d/werft
visudo -cqf /etc/sudoers.d/werft >/dev/null
sync
systemd-run --quiet --on-active=2 systemctl poweroff --check-inhibitors=no
