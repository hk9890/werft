package steps

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/hk9890/werft/internal/domxml"
	"github.com/hk9890/werft/internal/failure"
	"github.com/hk9890/werft/internal/guest"
	"github.com/hk9890/werft/internal/guest/assets"
	"github.com/hk9890/werft/internal/pipeline"
	"github.com/hk9890/werft/internal/resetpoint"
	"github.com/hk9890/werft/internal/secret"
)

// userBusEnv gives an SSH command the user bus alone, for calls that can come
// before the desktop session has a display. Every other command that needs
// the session takes guest.SessionCommand.
const userBusEnv = `env XDG_RUNTIME_DIR=/run/user/$(id -u) DBUS_SESSION_BUS_ADDRESS=unix:path=/run/user/$(id -u)/bus`

// VerifyGuestPassword checks the guest password with one sudo call right
// after SSH comes up, so a typo costs the reset and not half an hour.
type VerifyGuestPassword struct{}

func (VerifyGuestPassword) Check(r *pipeline.Run) error {
	declarePassword(r)
	return nil
}

func (VerifyGuestPassword) Run(r *pipeline.Run) error {
	err := r.Root("true")
	switch {
	case err == nil:
		return nil
	case exited(err):
		return failure.New(failure.Failed, "sudo in %s did not accept the password", r.Domain)
	}
	return failure.Wrap(failure.Failed, err, "could not check the password with sudo in %s", r.Domain)
}

// exited says whether err is a guest command that ran and failed, not a
// login or connection that failed.
func exited(err error) bool {
	var exit *guest.ExitError
	return errors.As(err, &exit)
}

// Desktop logs the user of a lease in to the desktop and unlocks the default
// keyring with the guest password, which the caller set in r. The guest
// family of r must name a desktop session. A family with GDM autologin gets
// it, and it stays on: the lease is thrown away. Any other family logs in by
// itself. The steps are those of provision, run without its runner: a lease
// keeps nothing to clean up.
func Desktop(r *pipeline.Run) error {
	if _, err := desktopSession(r); err != nil {
		return err
	}
	entries := []pipeline.Entry{
		{Name: "autologin", Step: &Autologin{}},
		{Name: "upload", Step: Upload{}},
		{Name: "wait-session", Step: WaitSession{}},
		{Name: "unlock-keyring", Step: UnlockKeyring{}},
	}
	for _, e := range entries {
		if err := e.Step.Run(r); err != nil {
			return failure.Wrap(failure.KindOf(err), err, "log in to the desktop: %s", e.Name)
		}
	}
	return KeepAwake(r)
}

// KeepAwake waits for the variables of the desktop session of r, then runs
// keep_awake of its guest family there: a command such as xset needs the
// display, and a boot can undo what it set. A keep_awake that fails is no
// failure. The error is an interrupt.
func KeepAwake(r *pipeline.Run) error {
	if err := WaitVariables(r); err != nil {
		return err
	}
	if keep := r.Families[r.Family].KeepAwake; keep != "" {
		if err := r.Exec(guest.SessionCommand(keep), nil); err != nil {
			r.Printf("warning: the desktop of %s can lock its screen when idle: %v", r.Domain, err)
		}
	}
	return nil
}

// variablesTimeout is how long WaitVariables waits.
const variablesTimeout = 30 * time.Second

// WaitVariables waits until the desktop session gave its variables to the
// systemd user manager, where guest.SessionCommand reads them. The session
// process runs some seconds before that. A desktop that never gives them is
// no failure: a command then runs without them. The error is an interrupt.
func WaitVariables(r *pipeline.Run) error {
	err := r.Poll(variablesTimeout, time.Second, "no display", func() bool { return r.Probe(guest.SessionArgv("true")) })
	if failure.Is(err, failure.Timeout) {
		r.Printf("warning: the desktop session of %s names no display to its user manager, so werft run cannot start desktop apps there", r.Domain)
		return nil
	}
	return err
}

// systemdVersion prints the major systemd version of the guest.
const systemdVersion = `systemctl --version | sed -n '1s/^systemd \([0-9]*\).*/\1/p'`

// DetectGuest sets the guest family with the detect probes of r.Families,
// and writes the systemd version of the guest into the domain description,
// so a reset point taken later holds it for seal. A guest that matches no
// probe gets no family: the steps with a family key skip, and the desktop
// steps fail.
type DetectGuest struct{}

func (DetectGuest) Check(*pipeline.Run) error { return nil }

func (DetectGuest) Run(r *pipeline.Run) error {
	var err error
	if r.Family, err = r.Families.Detect(func(cmd string) (bool, error) {
		held, err := guest.Holds(r.Shell.Run(r.Ctx, r.Addr, cmd, nil, io.Discard, io.Discard))
		if err != nil {
			return false, failure.Wrap(failure.Failed, err, "could not run the family probes in %s", r.Domain)
		}
		return held, nil
	}); err != nil {
		return err
	}
	out, err := r.Output(systemdVersion, nil)
	if err != nil {
		return failure.Wrap(failure.Failed, err, "could not read the systemd version of %s", r.Domain)
	}
	version, err := strconv.Atoi(out)
	if err != nil {
		return failure.New(failure.Failed, "%s printed %q, not a systemd version", r.Domain, out)
	}
	if r.Family == "" {
		r.Printf("%s matches no guest family, so steps with a family key skip; systemd %d", r.Domain, version)
	} else {
		r.Printf("%s is a %s guest with systemd %d", r.Domain, r.Family, version)
	}
	return setDescriptionLine(r, domxml.IsSystemdLine, domxml.SystemdLine(version))
}

// setDescriptionLine replaces the lines of the domain description that
// match old with line, or only removes them when line is empty. The rest of
// the description, blank lines too, stays.
func setDescriptionLine(r *pipeline.Run, old func(string) bool, line string) error {
	desc, err := r.H.DomainDescription(r.Domain)
	if err != nil {
		return err
	}
	desc = strings.TrimRight(desc, "\n")
	var kept []string
	if desc != "" {
		for _, l := range strings.Split(desc, "\n") {
			if !old(l) {
				kept = append(kept, l)
			}
		}
	}
	if line != "" {
		kept = append(kept, line)
	}
	if next := strings.Join(kept, "\n"); next != desc {
		return r.H.SetDomainDescription(r.Domain, next)
	}
	return nil
}

// Hostname names the guest after its domain, so ssh <domain> resolves over
// mDNS.
type Hostname struct{}

func (Hostname) Check(r *pipeline.Run) error {
	declarePassword(r)
	return nil
}

func (Hostname) Run(r *pipeline.Run) error {
	r.Printf("Naming %s after its domain", r.Domain)
	if err := r.Root(assets.Hostname, r.Domain); err != nil {
		return failure.Wrap(failure.Failed, err, "could not set the hostname of %s", r.Domain)
	}
	return nil
}

// luksRootProbe succeeds when the root file system sits on a LUKS volume. -v
// drops the [/subvolume] findmnt appends on btrfs; lsblk -s lists the device
// and every one beneath it.
const luksRootProbe = `lsblk -sno TYPE "$(findmnt -nvo SOURCE /)" | grep -qx crypt`

// LUKSMark probes the root disk for LUKS and sets or clears the LUKS marker
// in the domain description; the rest of the description stays.
type LUKSMark struct{}

func (LUKSMark) Check(*pipeline.Run) error { return nil }

func (LUKSMark) Run(r *pipeline.Run) error {
	err := r.Shell.Run(r.Ctx, r.Addr, luksRootProbe, nil, io.Discard, io.Discard)
	if err != nil && !exited(err) {
		return failure.Wrap(failure.Failed, err, "could not probe the root disk of %s for LUKS", r.Domain)
	}
	marker := ""
	if err == nil {
		r.Printf("The disk of %s asks for a password at boot; werft types the guest password there", r.Domain)
		marker = domxml.LUKSMarker
	}
	return setDescriptionLine(r, domxml.IsLUKSMarker, marker)
}

const (
	gdmConf        = "/etc/gdm3/custom.conf"
	displayManager = "/etc/systemd/system/display-manager.service"
)

// autologinOffProbe succeeds while no display manager logs the user in by
// itself. With GDM, custom.conf must be readable and turn neither automatic
// nor timed login on, so the stock file with the keys commented out passes;
// GDM reads 1 as true; and the enabled display manager, if any, must be GDM.
// Without the file it succeeds only where no display manager is enabled,
// such as on Ubuntu Server: another login manager, or a directory the user
// cannot read, can hide an automatic login.
const autologinOffProbe = `if [ -f ` + gdmConf + ` ]; then [ -r ` + gdmConf + ` ] && ! grep -Eiq "^[[:space:]]*(AutomaticLoginEnable|TimedLoginEnable)[[:space:]]*=[[:space:]]*(true|1)[[:space:]]*$" ` + gdmConf + ` && { [ ! -e ` + displayManager + ` ] || readlink -f ` + displayManager + ` | grep -Eq "/gdm3?\.service$"; }; else [ ! -e ` + displayManager + ` ]; fi`

// gdmProbe succeeds where custom.conf of GDM exists: the autologin step
// keeps it aside and puts it back.
const gdmProbe = `[ -f ` + gdmConf + ` ]`

// autologinScript writes a new file in place of custom.conf, so a link
// stays a link to its untouched target, and the restore puts the link back.
const autologinScript = `set -e
cp -a "$2" "$2.werft"
printf "[daemon]\nAutomaticLoginEnable=true\nAutomaticLogin=%s\n" "$1" >"$2.new"
mv -f "$2.new" "$2"
systemctl restart gdm`

const autologinRestore = `[ ! -e "$1.werft" ] || mv -f "$1.werft" "$1"`

// Autologin turns GDM automatic login on for the run in a guest family with
// autologin "gdm", so nobody has to log in at the VM, and puts the guest's
// own file back in cleanup. GDM reads the file only at start; nobody is
// logged in yet, so the restart costs nothing. The cleanup restarts
// nothing, so a guest left running keeps its session. A family without
// autologin logs its user in by itself, so the step does nothing there; a
// guest without a family, or without GDM, fails before it changes anything.
// With Prepare it only checks that the guest logs nobody in by itself, as
// autologinOffProbe says: the base stays as a person gets it, and the clone
// must ask for a password.
type Autologin struct {
	Prepare bool
	domain  string
}

func (a *Autologin) Check(r *pipeline.Run) error {
	if !a.Prepare {
		declarePassword(r)
	}
	return nil
}

func (a *Autologin) Run(r *pipeline.Run) error {
	f, known := r.Families[r.Family]
	if a.Prepare {
		if !known || f.Autologin == "" {
			return nil
		}
		off, err := guest.Holds(r.Shell.Run(r.Ctx, r.Addr, autologinOffProbe, nil, io.Discard, io.Discard))
		if err != nil {
			return failure.Wrap(failure.Failed, err, "could not check automatic login in %s", r.Domain)
		}
		if !off {
			return failure.New(failure.Conflict, "%s can log its user in by itself: GDM automatic or timed login is on in %s, that file is unreadable or missing while a display manager is enabled, or the enabled display manager is not GDM. The base must keep its login by password so %s asks for one (provision turns automatic login on for its own run). Turn off automatic and timed login in %s; for a display manager other than GDM, give the guest a family without autologin in config.toml. Then run werft prepare %s again", r.Domain, gdmConf, r.Domain+resetpoint.FullSuffix, gdmConf, r.Domain)
		}
		return nil
	}
	if !known {
		return noFamily(r)
	}
	if f.Autologin == "" {
		r.Printf("%s logs its user in by itself", r.Family)
		return nil
	}
	installed, err := guest.Holds(r.Shell.Run(r.Ctx, r.Addr, gdmProbe, nil, io.Discard, io.Discard))
	if err != nil {
		return failure.Wrap(failure.Failed, err, "could not look for GDM in %s", r.Domain)
	}
	if !installed {
		return failure.New(failure.Unsupported, "%s has no %s, but the family %q sets autologin \"gdm\", so werft cannot log %s in to a desktop there. Give a guest without a GDM desktop a family of its own in config.toml", r.Domain, gdmConf, r.Family, r.User)
	}
	r.Printf("Logging %s in to %s automatically for the run", r.User, r.Domain)
	a.domain = r.Domain
	if err := r.Root(autologinScript, r.User, gdmConf); err != nil {
		return failure.Wrap(failure.Failed, err, "could not turn on automatic login in %s", r.Domain)
	}
	return nil
}

func (a *Autologin) Cleanup(r *pipeline.Run) error {
	if a.domain == "" {
		return nil
	}
	err := onGuest(r, a.domain, func() error { return r.Root(autologinRestore, gdmConf) })
	if err != nil {
		return failure.Wrap(failure.Failed, err, "could not turn automatic login off again; restore %s from %s.werft in %s", gdmConf, gdmConf, a.domain)
	}
	a.domain = ""
	r.Printf("%s is back, so %s logs in with a password again", gdmConf, r.User)
	return nil
}

// onGuest runs fn with r reaching the running domain, whatever domain the
// run acts on now. A cleanup uses it: the guest may have rebooted since its
// step ran, and the run may have moved on to the clone.
func onGuest(r *pipeline.Run, domain string, fn func() error) error {
	saved, savedAddr := r.Domain, r.Addr
	defer func() { r.Domain, r.Addr = saved, savedAddr }()
	r.Domain = domain
	running, err := r.Running()
	if err != nil {
		return err
	}
	if !running {
		return fmt.Errorf("%s is not running", domain)
	}
	if !r.Reach("true") {
		return fmt.Errorf("%s does not answer on SSH", domain)
	}
	return fn()
}

// Upload empties the guest directory and copies the embedded helpers and
// the given host files into it. A boot empties it again.
type Upload struct{ Files []string }

func (u Upload) Check(*pipeline.Run) error {
	if err := guest.WriteTar(io.Discard, u.files()); err != nil {
		return failure.Wrap(failure.Usage, err, "upload")
	}
	return nil
}

func (u Upload) files() []guest.File {
	files := assets.Helpers()
	for _, f := range u.Files {
		files = append(files, guest.File{Name: path.Base(f), Source: f})
	}
	return files
}

func (u Upload) Run(r *pipeline.Run) error {
	if err := guest.Copy(r.Ctx, r.Shell, r.Addr, r.GuestDir, u.files(), r.Out); err != nil {
		return failure.Wrap(failure.Failed, err, "could not copy the files into %s", r.Domain)
	}
	return nil
}

// WaitSession waits for the session process of the guest family, run by the
// user. A greeter can run the same process as its own user, as GDM does
// with gnome-shell, so only the user's counts.
type WaitSession struct{}

func (WaitSession) Check(*pipeline.Run) error { return nil }

func (WaitSession) Run(r *pipeline.Run) error {
	process, err := desktopSession(r)
	if err != nil {
		return err
	}
	probe := sessionProbe(process)
	if err := r.Poll(sessionTimeout, pollInterval, fmt.Sprintf("no desktop session of %s came up in %s", r.User, r.Domain), func() bool { return r.Probe(probe) }); err != nil {
		return err
	}
	r.Printf("Desktop session is up in %s", r.Domain)
	return nil
}

func sessionProbe(process string) string { return `pgrep -u "$(id -u)" -x ` + guest.Quote(process) }

// desktopSession is the session process of the guest family of r.
func desktopSession(r *pipeline.Run) (string, error) {
	f, known := r.Families[r.Family]
	switch {
	case !known:
		return "", noFamily(r)
	case f.Session == "":
		return "", failure.New(failure.Unsupported, "the family %q of %s names no desktop session (session in config.toml)", r.Family, r.Domain)
	}
	return f.Session, nil
}

func noFamily(r *pipeline.Run) error {
	return failure.New(failure.Unsupported, "%s matches no guest family; add [families.<name>] to config.toml", r.Domain)
}

var keyringPath = regexp.MustCompile(`^/org/freedesktop/secrets/collection/[A-Za-z0-9_]+$`)

const secretServiceQuery = userBusEnv + " busctl --user get-property org.freedesktop.secrets /org/freedesktop/secrets org.freedesktop.Secret.Service Collections"

// UnlockKeyring unlocks the default keyring, or creates the login keyring on
// a base that has none, with the guest password: an automatic login leaves
// it locked, and gh keeps its token in it. It needs the helper upload copies.
type UnlockKeyring struct{}

func (UnlockKeyring) Check(r *pipeline.Run) error {
	declarePassword(r)
	return nil
}

func (UnlockKeyring) Run(r *pipeline.Run) error {
	if err := r.Poll(sessionTimeout, pollInterval, "the Secret Service did not answer in "+r.Domain, func() bool { return r.Probe(secretServiceQuery) }); err != nil {
		return err
	}
	r.Printf("Unlocking the default keyring in %s", r.Domain)
	keyring, err := r.Output(userBusEnv+" gjs "+guest.Quote(r.GuestDir+"/unlock-keyring.js"), guest.Line(r.Secret(pipeline.GuestPassword)))
	if err != nil {
		return failure.Wrap(failure.Failed, err, "the password did not unlock or create the default keyring in %s", r.Domain)
	}
	if !keyringPath.MatchString(keyring) {
		return failure.New(failure.Failed, "the keyring helper in %s named no keyring: %q", r.Domain, keyring)
	}
	if !r.Probe(userBusEnv + " busctl --user get-property org.freedesktop.secrets " + keyring + " org.freedesktop.Secret.Collection Locked | grep -qx 'b false'") {
		return failure.New(failure.Failed, "the default keyring in %s is still locked", r.Domain)
	}
	return nil
}

const guestSudoers = "/etc/sudoers.d/90-werft-provision"

// grantSudo writes the grant for user $1 to file $2. verifypw=any lets
// sudo -v pass too: classic sudo asks there while any rule of the user, such
// as the one of group wheel, asks. sudo-rs ignores verifypw.
const grantSudo = `umask 227; printf "%s ALL=(ALL) NOPASSWD:ALL\nDefaults:%s verifypw=any\n" "$1" "$1" >"$2"`

// SudoGrant opens passwordless sudo for the guest user, for scripts that call
// sudo with no terminal to ask on, and closes it in cleanup. Neither the base
// nor the clone carries it.
type SudoGrant struct{ domain string }

func (s *SudoGrant) Check(r *pipeline.Run) error {
	declarePassword(r)
	return nil
}

func (s *SudoGrant) Run(r *pipeline.Run) error {
	r.Printf("Opening sudo in %s", r.Domain)
	// Set first: a grant that fails after the guest wrote the file is still
	// taken back.
	s.domain = r.Domain
	if err := r.Root(grantSudo, r.User, guestSudoers); err != nil {
		return failure.Wrap(failure.Failed, err, "could not open sudo in %s", r.Domain)
	}
	return nil
}

func (s *SudoGrant) Cleanup(r *pipeline.Run) error {
	if s.domain == "" {
		return nil
	}
	if err := onGuest(r, s.domain, func() error { return r.Root(`rm -f "$1"`, guestSudoers) }); err != nil {
		return failure.Wrap(failure.Failed, err, "could not close sudo again; remove %s in %s", guestSudoers, s.domain)
	}
	s.domain = ""
	r.Printf("sudo asks for the password again")
	return nil
}

const pinentryScript = `set -e
dir="${XDG_RUNTIME_DIR:-/run/user/$(id -u)}"
(umask 077; cat >"$dir/werft-passphrase")
conf="$HOME/.gnupg/gpg-agent.conf"
mkdir -p "$HOME/.gnupg"
chmod 700 "$HOME/.gnupg"
[ -e "$conf" ] || : >"$conf.werft-created"
if [ -s "$conf" ] && [ -n "$(tail -c 1 "$conf")" ]; then printf '\n' >>"$conf"; fi
printf 'pinentry-program %s/pinentry-auto\n' "$1" >>"$conf"
gpgconf --kill gpg-agent 2>/dev/null || true`

// pinentryRemove rewrites the file in place, so it keeps its owner and mode.
const pinentryRemove = `dir="${XDG_RUNTIME_DIR:-/run/user/$(id -u)}"
rm -f "$dir/werft-passphrase"
conf="$HOME/.gnupg/gpg-agent.conf"
if [ -e "$conf.werft-created" ]; then
    rm -f "$conf" "$conf.werft-created"
elif [ -f "$conf" ]; then
    grep -vxF "pinentry-program $1/pinentry-auto" "$conf" >"$conf.werft-tmp" || true
    cat "$conf.werft-tmp" >"$conf"
    rm -f "$conf.werft-tmp"
fi
gpgconf --kill gpg-agent 2>/dev/null || true`

// Pinentry routes gpg-agent's passphrase prompts to the pinentry-auto stub,
// which answers with the secret. The secret lives in the user's runtime
// directory, a tmpfs, never on the disk. Cleanup removes both, so the image
// asks a person again.
type Pinentry struct {
	Secret string
	Spec   secret.Spec
	domain string
}

func (p *Pinentry) Check(r *pipeline.Run) error {
	r.Declare(p.Secret, p.Spec)
	return nil
}

func (p *Pinentry) Run(r *pipeline.Run) error {
	r.Printf("Routing GPG passphrase prompts in %s to pinentry-auto", r.Domain)
	p.domain = r.Domain
	return r.Exec(guest.ScriptCommand(pinentryScript, r.GuestDir), guest.Line(r.Secret(p.Secret)))
}

func (p *Pinentry) Cleanup(r *pipeline.Run) error {
	if p.domain == "" {
		return nil
	}
	if err := onGuest(r, p.domain, func() error { return r.Exec(guest.ScriptCommand(pinentryRemove, r.GuestDir), nil) }); err != nil {
		return failure.Wrap(failure.Failed, err, "could not remove pinentry-auto from ~/.gnupg/gpg-agent.conf in %s", p.domain)
	}
	p.domain = ""
	return nil
}

// Run runs a command in the guest directory, with a secret on stdin when one
// is named.
type Run struct {
	Command string
	Secret  string
	Spec    secret.Spec
}

func (s Run) Check(r *pipeline.Run) error {
	if s.Secret != "" {
		r.Declare(s.Secret, s.Spec)
	}
	return nil
}

func (s Run) Run(r *pipeline.Run) error {
	r.Printf("Running in %s: %s", r.Domain, s.Command)
	var stdin io.Reader
	if s.Secret != "" {
		stdin = guest.Line(r.Secret(s.Secret))
	}
	cmd := fmt.Sprintf("mkdir -p %s && cd %s && %s", guest.Quote(r.GuestDir), guest.Quote(r.GuestDir), s.Command)
	if err := r.Exec(cmd, stdin); err != nil {
		return failure.Wrap(failure.Failed, err, "the command failed in %s", r.Domain)
	}
	return nil
}

// Checks copies a host directory of checks into the guest directory, runs
// its entry script there and fails with checks_failed when it fails.
type Checks struct {
	Dir     string
	Command string
}

func (c Checks) Check(*pipeline.Run) error {
	if err := guest.WriteTar(io.Discard, c.files()); err != nil {
		return failure.Wrap(failure.Usage, err, "checks")
	}
	info, err := os.Stat(filepath.Join(c.Dir, c.entry()))
	if err != nil {
		return failure.Wrap(failure.Usage, err, "checks: the script")
	}
	if info.IsDir() {
		return failure.New(failure.Usage, "checks: the script %s in %s is a directory", c.entry(), c.Dir)
	}
	return nil
}

func (c Checks) files() []guest.File { return []guest.File{{Name: ".", Source: c.Dir}} }

// entry is the script to run, relative to Dir.
func (c Checks) entry() string {
	if c.Command == "" {
		return "run.sh"
	}
	return c.Command
}

func (c Checks) Run(r *pipeline.Run) error {
	dir := r.GuestDir + "/" + path.Base(c.Dir)
	if err := guest.Copy(r.Ctx, r.Shell, r.Addr, dir, c.files(), r.Out); err != nil {
		return failure.Wrap(failure.Failed, err, "could not copy the checks into %s", r.Domain)
	}
	r.Printf("Running the checks of %s in %s", c.Dir, r.Domain)
	if err := r.Exec("cd "+guest.Quote(dir)+" && bash "+guest.Quote(c.entry()), nil); err != nil {
		if !exited(err) {
			return failure.Wrap(failure.Failed, err, "could not run the checks in %s", r.Domain)
		}
		r.Printf("checks: FAIL")
		return failure.Wrap(failure.ChecksFailed, err, "the checks failed in %s", r.Domain)
	}
	r.Printf("checks: PASS")
	return nil
}
