#!/usr/bin/env bash
# Wait until no boot-time job holds the system package manager.
#
# A freshly installed Ubuntu runs apt-daily and apt-daily-upgrade
# (unattended-upgrades) right after its first boot, and snapd seeds its snaps.
# While they run, apt-get fails at once on the dpkg, package-list or archive
# lock, and snap refuses to install. Waiting once before the first package
# operation is not enough: the apt-daily timers can start the jobs again while
# the install runs. So the wait first stops the active apt-daily timers, and
# the caller starts them again with resume_apt_timers when it is done. A
# reboot starts them too: stop does not disable them. The wait also gives apt
# a lock timeout, so an apt-get install that meets the dpkg lock of another
# apt run waits in place of failing. The file stays on the machine.
#
# werft copies it into the guest with its other helpers; a recipe script
# sources it before its first package operation, and calls resume_apt_timers
# when it exits, from an EXIT trap. Needs sudo: the lock holders are root
# processes that fuser can only see as root. A no-op without apt-get.
#
# The setup repo carries its own copy, scripts/common/wait-for-package-manager.sh.
# Make a fix to this file there too.

PACKAGE_MANAGER_WAIT_TIMEOUT="${PACKAGE_MANAGER_WAIT_TIMEOUT:-1800}"
APT_LOCK_TIMEOUT_CONF="${APT_LOCK_TIMEOUT_CONF:-/etc/apt/apt.conf.d/90setup-lock-timeout}"
APT_LOCK_TIMEOUT=600
_PAUSED_APT_TIMERS=()

_package_manager_busy() {
    local unit state
    for unit in apt-daily.service apt-daily-upgrade.service; do
        state="$(systemctl show -p ActiveState --value "$unit" 2>/dev/null)"
        case "$state" in
            activating|active|deactivating|reloading) return 0 ;;
        esac
    done
    sudo fuser /var/lib/dpkg/lock-frontend /var/lib/dpkg/lock \
        /var/lib/apt/lists/lock /var/cache/apt/archives/lock >/dev/null 2>&1
}

_pause_apt_timers() {
    local timer
    for timer in apt-daily.timer apt-daily-upgrade.timer; do
        if systemctl is-active --quiet "$timer" 2>/dev/null &&
            sudo systemctl stop "$timer"; then
            _PAUSED_APT_TIMERS+=("$timer")
        fi
    done
}

resume_apt_timers() {
    (( ${#_PAUSED_APT_TIMERS[@]} )) || return 0
    sudo systemctl start "${_PAUSED_APT_TIMERS[@]}"
    _PAUSED_APT_TIMERS=()
}

wait_for_package_manager() {
    command -v apt-get >/dev/null 2>&1 || return 0

    _pause_apt_timers

    local waited=0
    while _package_manager_busy; do
        if (( waited >= PACKAGE_MANAGER_WAIT_TIMEOUT )); then
            echo "The package manager is still busy after ${waited}s — check: systemctl status apt-daily-upgrade.service" >&2
            return 1
        fi
        # Printed on stderr so --quiet runs, which drop stdout, still show it.
        (( waited % 60 == 0 )) &&
            echo "Waiting for boot-time package jobs (unattended-upgrades) to finish... ${waited}s" >&2
        sleep 10
        waited=$(( waited + 10 ))
    done

    printf 'DPkg::Lock::Timeout "%s";\n' "$APT_LOCK_TIMEOUT" |
        sudo install -m 0644 /dev/stdin "$APT_LOCK_TIMEOUT_CONF" || {
            echo "Could not write the apt lock timeout to $APT_LOCK_TIMEOUT_CONF" >&2
            return 1
        }

    if command -v snap >/dev/null 2>&1; then
        sudo snap wait system seed.loaded
    fi
}
