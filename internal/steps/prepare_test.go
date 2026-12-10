package steps_test

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"

	"github.com/hk9890/werft/internal/domxml"
	"github.com/hk9890/werft/internal/failure"
	"github.com/hk9890/werft/internal/resetpoint"
	"github.com/hk9890/werft/internal/steps"
	"github.com/hk9890/werft/internal/virt"
)

func freshWorld(t *testing.T) *world {
	w := newWorld(t)
	must(t, w.fake.DeleteSnapshot(vm, resetpoint.ProvisionBase))
	return w
}

func TestPrepare(t *testing.T) {
	w := freshWorld(t)
	if _, err := w.run(steps.Prepare(), false); err != nil {
		t.Fatalf("prepare: %v\n%s", err, w.out.String())
	}
	w.assertSequence("the guest is checked, named, powered off from inside, then snapshotted",
		"^secret Password of tester", "^StartDomain testvm$", "^ssh true$", "^ssh \\[ -d /usr/share/omarchy \\]$", "^ssh systemctl --version",
		"AutomaticLoginEnable", "^ssh sudo -k -S -p '' sh -c 'true' sh$", "grep -qx crypt$",
		"hostnamectl set-hostname.* sh 'testvm'$", "systemctl poweroff", "^CreateSnapshot testvm provision-base$")
	if w.index("^ssh-copy-id") >= 0 || w.index("^viewer open") >= 0 {
		t.Error("a ready guest got the key again, or a window")
	}
	if desc, _ := w.fake.DomainDescription(vm); desc != "my notes\n"+systemd259 {
		t.Errorf("description = %q, want the notes and the systemd version, and no LUKS marker", desc)
	}
}

// systemd259 is the description line of the systemd version of the guest.
var systemd259 = domxml.SystemdLine(259)

// A new systemd version replaces the old line, so a reset point taken next
// holds the version of its guest.
func TestPrepareReplacesTheSystemdVersion(t *testing.T) {
	w := freshWorld(t)
	must(t, w.fake.SetDomainDescription(vm, domxml.SystemdLine(255)+"\nmy notes"))
	if _, err := w.run(steps.Prepare(), false); err != nil {
		t.Fatalf("prepare: %v", err)
	}
	if desc, _ := w.fake.DomainDescription(vm); desc != "my notes\n"+systemd259 {
		t.Errorf("description = %q", desc)
	}
	text, err := w.fake.SnapshotXML(vm, resetpoint.ProvisionBase)
	must(t, err)
	if !strings.Contains(text, systemd259) {
		t.Error("the reset point holds no systemd version")
	}
}

func TestPrepareAsksBeforeItRetakesTheBase(t *testing.T) {
	w := newWorld(t)
	w.term.tty = false
	_, err := w.run(steps.Prepare(), false)
	if !failure.Is(err, failure.NeedsConfirmation) {
		t.Fatalf("err = %v", err)
	}
	if w.index("^StartDomain") >= 0 {
		t.Error("prepare started the VM before the answer")
	}

	w = newWorld(t)
	if _, err := w.run(steps.Prepare(), true); err != nil {
		t.Fatal(err)
	}
	w.assertSequence("the old base goes before the new one is taken",
		"^DeleteSnapshot testvm provision-base$", "^CreateSnapshot testvm provision-base$")
}

func TestPrepareCopiesTheKey(t *testing.T) {
	w := freshWorld(t)
	w.shell.keyRejected = true
	if _, err := w.run(steps.Prepare(), false); err != nil {
		t.Fatalf("prepare: %v", err)
	}
	w.assertSequence("the key goes in before the first root step",
		"^ssh-copy-id .*/werft/id_ed25519.pub tester@192.168.122.1$", "authorized_keys", "^ssh true$", "sh -c 'true' sh$")
	// sshd (PerSourcePenalties) resets a source with too many failed logins.
	if n := w.count("^ssh refused$"); n != 1 {
		t.Errorf("%d failed logins, want one before the key copy and no more", n)
	}
	if got := authorizedKeys(w); got != werftPubKey+"\n"+userPubKey+"\n" {
		t.Errorf("authorized_keys got %q, want the werft key and the user's key", got)
	}
}

// authorizedKeys is what prepare gave the guest for its authorized_keys.
func authorizedKeys(w *world) string {
	for _, s := range w.shell.stdin {
		if cmd, data, _ := strings.Cut(s, "\x00"); strings.Contains(cmd, "authorized_keys") {
			return data
		}
	}
	return ""
}

func TestPrepareNamesTheUserWhenTheKeyCopyFails(t *testing.T) {
	w := freshWorld(t)
	w.shell.keyRejected = true
	w.host.copyKeyErr = errors.New("exit status 1")
	_, err := w.run(steps.Prepare(), false)
	if err == nil || !strings.Contains(err.Error(), "the user in the VM must be tester") {
		t.Fatalf("err = %v", err)
	}
	if w.index("sh -c 'true' sh$") >= 0 {
		t.Error("prepare went on without the key")
	}
}

// A guest that accepts the werft key still gets the user's key, so ssh
// <name> works on a base werft alone prepared, and on its clone.
func TestPrepareAddsTheUsersKeyToAReadyGuest(t *testing.T) {
	w := freshWorld(t)
	if _, err := w.run(steps.Prepare(), false); err != nil {
		t.Fatalf("prepare: %v", err)
	}
	if got := authorizedKeys(w); got != werftPubKey+"\n"+userPubKey+"\n" {
		t.Errorf("authorized_keys got %q", got)
	}
}

func TestPrepareWithoutAUserKeyAddsTheWerftKey(t *testing.T) {
	w := freshWorld(t)
	must(t, os.Remove(w.userKey+".pub"))
	if _, err := w.run(steps.Prepare(), false); err != nil {
		t.Fatalf("prepare: %v", err)
	}
	if got := authorizedKeys(w); got != werftPubKey+"\n" {
		t.Errorf("authorized_keys got %q", got)
	}
}

// A guest without sshd gets the install commands and one window; with no
// SSH server in the person's time the run fails with a timeout.
func TestPrepareWithoutSSHServer(t *testing.T) {
	w := freshWorld(t)
	w.shell.fail["^true$"] = true
	_, err := w.run(steps.Prepare(), false)
	if !failure.Is(err, failure.Timeout) || !strings.Contains(err.Error(), "no SSH server answered in testvm") {
		t.Fatalf("err = %v", err)
	}
	if !strings.Contains(w.out.String(), "sudo apt install -y openssh-server") {
		t.Errorf("no install advice:\n%s", w.out.String())
	}
	if n := w.count("^viewer open testvm"); n != 1 {
		t.Errorf("%d windows opened, want one", n)
	}
	if w.index("^CreateSnapshot") >= 0 {
		t.Error("a base was taken")
	}
}

// An encrypted disk holds the guest without network until a person types
// its password; prepare says so and waits, and never types it.
func TestPrepareWithoutAddress(t *testing.T) {
	w := freshWorld(t)
	w.h.noLeases = true
	_, err := w.run(steps.Prepare(), false)
	if !failure.Is(err, failure.Timeout) || !strings.Contains(err.Error(), "testvm took no address") {
		t.Fatalf("err = %v", err)
	}
	if !strings.Contains(w.out.String(), "If its disk asks for a password, type it in its window") {
		t.Errorf("no disk password advice:\n%s", w.out.String())
	}
	if w.count("^viewer open testvm") != 1 || w.index("^SendKey") >= 0 || w.index("^ssh ") >= 0 {
		t.Errorf("want one window, no keys typed, no login:\n  %s", strings.Join(w.entries(), "\n  "))
	}
}

// libvirt keeps the lease of an earlier boot until it expires: it is no
// sign that the guest left its initramfs.
func TestPrepareWaitsForALeaseNewerThanTheStart(t *testing.T) {
	w := freshWorld(t)
	w.h.staleLeases = true
	_, err := w.run(steps.Prepare(), false)
	if !failure.Is(err, failure.Timeout) || !strings.Contains(err.Error(), "testvm took no address") {
		t.Fatalf("err = %v", err)
	}
	if !strings.Contains(w.out.String(), "If its disk asks for a password, type it in its window") || w.index("^ssh ") >= 0 {
		t.Errorf("want the disk password advice and no login:\n%s", w.out.String())
	}
}

func TestPrepareWithoutDisplayNamesTheViewerCommand(t *testing.T) {
	w := freshWorld(t)
	w.host.display = false
	w.h.noLeases = true
	if _, err := w.run(steps.Prepare(), false); err == nil {
		t.Fatal("prepare succeeded")
	}
	if !strings.Contains(w.out.String(), "virt-viewer -c qemu:///system --wait --reconnect testvm") || w.index("^viewer open") >= 0 {
		t.Errorf("want the hint and no window:\n%s", w.out.String())
	}
}

func TestPrepareAddsTheKeyOverTheUsersOwnKey(t *testing.T) {
	w := freshWorld(t)
	w.shell.userKeyOnly = true
	if _, err := w.run(steps.Prepare(), false); err != nil {
		t.Fatalf("prepare: %v\n%s", err, w.out.String())
	}
	w.assertSequence("the werft key goes in over the working login, before the first root step",
		"^ssh true$", "^ssh umask 077 .*authorized_keys", "^ssh true$", "sh -c 'true' sh$")
	if w.index("^ssh-copy-id") >= 0 {
		t.Error("ssh-copy-id asked for a password though a key worked")
	}
	if got := authorizedKeys(w); got != werftPubKey+"\n"+userPubKey+"\n" {
		t.Errorf("authorized_keys got %q, want the werft key and the user's key", got)
	}
	if n := w.count("^ssh refused$"); n != 0 {
		t.Errorf("%d failed logins, want none: the user's key works", n)
	}
}

func TestPrepareOmarchyMarksTheDisk(t *testing.T) {
	w := freshWorld(t)
	w.shell.omarchy, w.shell.osID, w.shell.luks = true, "arch", true
	if _, err := w.run(steps.Prepare(), false); err != nil {
		t.Fatalf("prepare: %v", err)
	}
	if w.index("AutomaticLoginEnable") >= 0 {
		t.Error("an Omarchy guest was asked about GDM")
	}
	desc, _ := w.fake.DomainDescription(vm)
	if desc != "my notes\n"+systemd259+"\n"+domxml.LUKSMarker {
		t.Errorf("description = %q", desc)
	}
	if w.index("^SendKey") >= 0 {
		t.Error("prepare typed the disk password")
	}
}

func TestPrepareClearsAStaleMarker(t *testing.T) {
	w := freshWorld(t)
	must(t, w.fake.SetDomainDescription(vm, "my notes\n"+domxml.LUKSMarker))
	if _, err := w.run(steps.Prepare(), false); err != nil {
		t.Fatalf("prepare: %v", err)
	}
	if desc, _ := w.fake.DomainDescription(vm); desc != "my notes\n"+systemd259 {
		t.Errorf("description = %q", desc)
	}
}

func TestPrepareRefusesAutologin(t *testing.T) {
	w := freshWorld(t)
	w.shell.fail["AutomaticLoginEnable"] = true
	_, err := w.run(steps.Prepare(), false)
	if !failure.Is(err, failure.Conflict) || !strings.Contains(err.Error(), "automatic or timed login is on in testvm") {
		t.Fatalf("err = %v", err)
	}
	if w.index("systemctl poweroff") >= 0 {
		t.Error("a guest with automatic login was powered off")
	}
	if s, _ := w.fake.DomainState(vm); s != virt.StateRunning {
		t.Errorf("testvm is %s", s)
	}
}

// A dropped connection says nothing about automatic login.
func TestPrepareDroppedAutologinProbeBlamesNoLogin(t *testing.T) {
	w := freshWorld(t)
	w.shell.drop["TimedLoginEnable"] = true
	_, err := w.run(steps.Prepare(), false)
	if err == nil || failure.Is(err, failure.Conflict) || !strings.Contains(err.Error(), "could not check automatic login in testvm") {
		t.Fatalf("err = %v, want a failed check and no conflict", err)
	}
}

func TestPrepareRejectedPasswordTakesNoBase(t *testing.T) {
	w := freshWorld(t)
	w.shell.fail["sh -c 'true' sh$"] = true
	_, err := w.run(steps.Prepare(), false)
	if err == nil || !strings.Contains(err.Error(), "did not accept the password") {
		t.Fatalf("err = %v", err)
	}
	if w.index("^CreateSnapshot") >= 0 {
		t.Error("a base was taken")
	}
}

// A dropped connection says nothing about the password.
func TestPrepareDroppedSudoCheckBlamesNoPassword(t *testing.T) {
	w := freshWorld(t)
	w.shell.drop["sh -c 'true' sh$"] = true
	_, err := w.run(steps.Prepare(), false)
	if err == nil || strings.Contains(err.Error(), "did not accept the password") || !strings.Contains(err.Error(), "closed by remote host") {
		t.Fatalf("err = %v, want the SSH error and no blame on the password", err)
	}
}

// A dropped LUKS probe says nothing about the disk: the marker stays, and
// no base is taken.
func TestPrepareDroppedLUKSProbeKeepsTheMarker(t *testing.T) {
	w := freshWorld(t)
	w.shell.omarchy, w.shell.osID, w.shell.luks = true, "arch", true
	must(t, w.fake.SetDomainDescription(vm, "my notes\n"+domxml.LUKSMarker))
	w.shell.drop["grep -qx crypt"] = true
	if _, err := w.run(steps.Prepare(), false); err == nil || !strings.Contains(err.Error(), "could not probe the root disk of testvm for LUKS") {
		t.Fatalf("err = %v", err)
	}
	if desc, _ := w.fake.DomainDescription(vm); desc != "my notes\n"+domxml.LUKSMarker+"\n"+systemd259 {
		t.Errorf("description = %q, want the marker kept", desc)
	}
	if w.index("^CreateSnapshot") >= 0 {
		t.Error("a base was taken")
	}
}

// A guest whose systemd version werft cannot read fails detect-guest; the
// description stays and no base is taken.
func TestPrepareUnreadableSystemdVersionFails(t *testing.T) {
	tests := []struct {
		name, want string
		guest      func(*shell)
	}{
		{"command fails", "could not read the systemd version of testvm", func(s *shell) { s.fail["^systemctl --version"] = true }},
		{"no number", `testvm printed "", not a systemd version`, func(s *shell) { s.systemd = 0 }},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			w := freshWorld(t)
			tt.guest(w.shell)
			_, err := w.run(steps.Prepare(), false)
			if !failure.Is(err, failure.Failed) || !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("err = %v, want failed with %q", err, tt.want)
			}
			if w.index("^SetDomainDescription") >= 0 || w.index("^CreateSnapshot") >= 0 {
				t.Error("the description changed, or a base was taken")
			}
		})
	}
}

func TestPrepareInterruptedInTheSSHWaitGivesNoAdvice(t *testing.T) {
	w := freshWorld(t)
	var cancel context.CancelFunc
	w.shell.onRun = func(string) { cancel() }
	_, err := w.runWithCancel(steps.Prepare(), &cancel)
	if err == nil || !strings.Contains(err.Error(), "interrupted while waiting") {
		t.Fatalf("err = %v", err)
	}
	if w.index("^viewer open") >= 0 || strings.Contains(w.out.String(), "has no SSH server") {
		t.Errorf("an interrupt got the advice for a guest without sshd:\n%s", w.out.String())
	}
}

// A vsock CID is in the live XML from the start, while an encrypted disk
// still holds the guest without network: only a DHCP lease is an address.
func TestPrepareWaitsForALeaseNotAVsockCID(t *testing.T) {
	w := freshWorld(t)
	text, err := w.fake.DomainXML(vm, true)
	must(t, err)
	_, err = w.fake.DefineDomain(strings.Replace(text, "</devices>", "<vsock model='virtio'><cid auto='yes'/></vsock></devices>", 1))
	must(t, err)
	w.h.noLeases = true
	_, err = w.run(steps.Prepare(), false)
	if !failure.Is(err, failure.Timeout) || !strings.Contains(err.Error(), "testvm took no address") {
		t.Fatalf("err = %v", err)
	}
	if !strings.Contains(w.out.String(), "If its disk asks for a password, type it in its window") || w.count("^viewer open testvm") != 1 {
		t.Errorf("want the disk password advice and one window:\n%s", w.out.String())
	}
	if cid, _ := virt.DomainAddresses(w.fake, vm); cid == "" {
		t.Error("the domain got no vsock CID; the test proves nothing")
	}
}

// oldLUKSMarker is the line werft v0.10.0 and earlier wrote.
const oldLUKSMarker = "vm: the disk asks for the guest password at boot"

// LUKSMark and DetectGuest change only their own lines; the user's text,
// blank lines too, stays as it is.
func TestPrepareKeepsTheBlankLinesOfTheDescription(t *testing.T) {
	const notes = "my notes\n\nmore"
	tests := []struct {
		name       string
		desc, want string
		luks       bool
	}{
		{"no LUKS", notes + "\n" + systemd259, notes + "\n" + systemd259, false},
		{"LUKS", notes, notes + "\n" + systemd259 + "\n" + domxml.LUKSMarker, true},
		{"LUKS gone", notes + "\n" + domxml.LUKSMarker, notes + "\n" + systemd259, false},
		{"empty, LUKS", "", systemd259 + "\n" + domxml.LUKSMarker, true},
		{"old LUKS line", notes + "\n" + oldLUKSMarker, notes + "\n" + systemd259 + "\n" + domxml.LUKSMarker, true},
		{"old LUKS line gone", notes + "\n" + oldLUKSMarker, notes + "\n" + systemd259, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			w := freshWorld(t)
			must(t, w.fake.SetDomainDescription(vm, tt.desc))
			w.shell.luks = tt.luks
			if _, err := w.run(steps.Prepare(), false); err != nil {
				t.Fatalf("prepare: %v", err)
			}
			if desc, _ := w.fake.DomainDescription(vm); desc != tt.want {
				t.Errorf("description = %q, want %q", desc, tt.want)
			}
			if tt.desc == tt.want && w.index("^SetDomainDescription") >= 0 {
				t.Error("an unchanged description was rewritten")
			}
		})
	}
}
