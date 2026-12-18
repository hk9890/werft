package guest

import "strconv"

// NoSession is the exit status of a SessionArgv command in a guest whose user
// has no desktop session.
const NoSession = 69

// sessionEnv gives a login over SSH the variables of the user's desktop
// session: the desktop hands them to the systemd user manager at login. It
// reads no stdin of the command. A value that systemd has to quote is not
// one of these variables in practice, and is skipped.
const sessionEnv = `: "${XDG_RUNTIME_DIR:=/run/user/$(id -u)}"
: "${DBUS_SESSION_BUS_ADDRESS:=unix:path=$XDG_RUNTIME_DIR/bus}"
export XDG_RUNTIME_DIR DBUS_SESSION_BUS_ADDRESS
while IFS= read -r line; do
	case $line in
	*"=$'"*) ;;
	DISPLAY=* | WAYLAND_DISPLAY=* | XAUTHORITY=* | XDG_CURRENT_DESKTOP=* | XDG_SESSION_TYPE=* | HYPRLAND_INSTANCE_SIGNATURE=* | SWAYSOCK=*)
		export "$line" ;;
	esac
done <<EOF
$(systemctl --user show-environment 2>/dev/null)
EOF
`

// SessionCommand runs cmd as a terminal in the desktop session of the user
// does: through the login shell of the user, with the variables of the
// session. Without a desktop session it still runs, with the user bus alone.
//
// ssh exits 255 for its own errors, and also for a command that a signal
// killed. So the login shell runs as a child, whose death by signal n becomes
// the status 128+n, and the status 255 of a command becomes 254.
func SessionCommand(cmd string) string {
	return ScriptCommand(sessionEnv+`"${SHELL:-/bin/sh}" -lc "$1"
code=$?
[ "$code" -ne 255 ] || code=254
exit "$code"`, cmd)
}

// SessionArgv runs the program argv[0] with the rest as its arguments in the
// desktop session of the user, and exits with NoSession when there is none.
func SessionArgv(argv ...string) string {
	return ScriptCommand(sessionEnv+`[ -n "${WAYLAND_DISPLAY-}${DISPLAY-}" ] || exit `+strconv.Itoa(NoSession)+`
exec "$@"`, argv...)
}
