#!/usr/bin/env bash
# Wait until no boot-time job holds the system package manager.
#
# A freshly installed Ubuntu runs apt-daily and apt-daily-upgrade
# (unattended-upgrades) right after its first boot, and snapd seeds its snaps.
# While they run, apt-get fails at once on the dpkg, package-list or archive
# lock, and snap refuses to install. Waiting once before the first package
# operation is not enough: the apt-daily timers can start the jobs again while
# the install runs. So the wait first masks the apt-daily timers for this boot,
# and the caller starts them again with resume_apt_timers when it is done. A
# runtime mask, not a stop: the postinst of an upgraded apt restarts a stopped
# timer, and skips a masked one. A reboot clears the mask. resume_apt_timers
# reads the mask from systemd, so a run after a killed one still undoes it.
# The wait also gives apt a lock timeout, so an apt-get install that meets the
# dpkg lock of another apt run waits in place of failing. The file stays on
# the machine.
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
APT_TIMERS=(apt-daily.timer apt-daily-upgrade.timer)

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
    sudo systemctl mask --runtime --now "${APT_TIMERS[@]}" >/dev/null 2>&1 ||
        echo "Warning: could not mask ${APT_TIMERS[*]}; an apt-daily run can take the apt locks during the install" >&2
}

# Never fails and never asks for a password: it runs at the exit of a long
# install, when the sudo ticket can have run out.
resume_apt_timers() {
    local timer
    for timer in "${APT_TIMERS[@]}"; do
        [[ "$(systemctl is-enabled "$timer" 2>/dev/null)" == masked-runtime ]] || continue
        if ! sudo -n systemctl unmask --runtime "$timer" >/dev/null 2>&1; then
            echo "Warning: $timer stays off until the next reboot; to start it now run: sudo systemctl unmask --runtime $timer && sudo systemctl start $timer" >&2
            continue
        fi
        [[ "$(systemctl is-enabled "$timer" 2>/dev/null)" == enabled ]] || continue
        sudo -n systemctl start "$timer" ||
            echo "Warning: $timer stays off until the next reboot; to start it now run: sudo systemctl start $timer" >&2
    done
    return 0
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
        sudo sh -c 'cat >"$1" && chmod 0644 "$1"' _ "$APT_LOCK_TIMEOUT_CONF" || {
            echo "Could not write the apt lock timeout to $APT_LOCK_TIMEOUT_CONF" >&2
            return 1
        }

    if command -v snap >/dev/null 2>&1; then
        sudo snap wait system seed.loaded
    fi
}
