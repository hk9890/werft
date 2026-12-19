package lease

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/hk9890/werft/internal/failure"
	"github.com/hk9890/werft/internal/guest"
	"github.com/hk9890/werft/internal/pipeline"
	"github.com/hk9890/werft/internal/steps"
	"github.com/hk9890/werft/internal/virt"
)

// ExpiryNotice is how long before its expiry a lease in use gets a warning.
const ExpiryNotice = 10 * time.Minute

// Running is the lease id for a command that uses its running VM.
func Running(e Env, id string) (Lease, error) {
	l, err := usable(e, id)
	if err != nil {
		return Lease{}, err
	}
	if l.State != virt.StateRunning.String() {
		return Lease{}, failure.New(failure.Conflict, "the VM of lease %s is %s; %s", id, l.State, nextStep(l))
	}
	return l, nil
}

// nextStep says how to get the VM of l running again.
func nextStep(l Lease) string {
	if restartable(l.State) {
		return "werft reboot " + l.ID + " starts it again"
	}
	return "release it with werft release " + l.ID + ", and take a new lease"
}

// restartable says whether Reboot can start a VM in state: one that is off,
// or that goes off by itself.
func restartable(state string) bool {
	return slices.Contains([]string{virt.StateRunning.String(), virt.StateShuttingDown.String(), virt.StateShutOff.String(), virt.StateCrashed.String()}, state)
}

// usable is the lease id, whatever the state of its VM. An expired lease is
// refused although its VM can still run: the next lease command of any agent
// destroys it, in the middle of what this command would start. A lease that
// expires within ExpiryNotice gets a warning.
func usable(e Env, id string) (Lease, error) {
	if !idPattern.MatchString(id) {
		return Lease{}, failure.New(failure.Usage, "%q is no lease id: werft lease prints one, 6 letters and digits", id)
	}
	all, err := scan(e)
	if err != nil {
		return Lease{}, err
	}
	i := slices.IndexFunc(all, func(f found) bool { return f.ID == id && f.owner != foreign })
	if i < 0 {
		return Lease{}, failure.New(failure.NotFound, "no lease %s: it was released, or it expired; take a new lease", id)
	}
	l, err := withState(e, all[i].Lease)
	if err != nil {
		return Lease{}, err
	}
	now := e.Now()
	if l.expired(now) {
		return Lease{}, failure.New(failure.NotFound, "lease %s expired at %s, and the next werft lease command destroys its VM; copy out what you need now with scp -F %s, then take a new lease", id, l.Expiry.Format(time.RFC3339), l.SSHConfig)
	}
	if l.User == "" {
		return Lease{}, failure.New(failure.Conflict, "lease %s still boots; wait until its werft lease call returns", id)
	}
	if left := l.Expiry.Sub(now); !l.Expiry.IsZero() && left < ExpiryNotice {
		e.printf("warning: lease %s expires in %v, and its VM is then destroyed; keep it with werft extend %s --for 1h", id, left.Round(time.Second), id)
	}
	return l, nil
}

// Run runs cmd through the login shell of the user of the running lease l,
// with the variables of its desktop session when it has one. exit is the
// status of cmd, nil when the connection failed and nobody knows it. A
// status other than 0 is the error kind command_failed.
func Run(e Env, l Lease, cmd string, stdin io.Reader, stdout, stderr io.Writer) (exit *int, err error) {
	err = e.Shell(l.SSHConfig).Run(e.Ctx, guest.Addr{User: l.User, Host: l.ID}, guest.SessionCommand(cmd), stdin, stdout, stderr)
	var failed *guest.ExitError
	switch {
	case err == nil:
		return new(int), nil
	case errors.As(err, &failed):
		return &failed.Code, failure.New(failure.CommandFailed, "the command in lease %s exited with status %d", l.ID, failed.Code)
	}
	return nil, failure.Wrap(failure.Failed, err, "the connection to lease %s failed, so the command may or may not have run to its end", l.ID)
}

const (
	// inhibitorTimeout is how long Reboot waits for what blocks a shutdown.
	inhibitorTimeout = 5 * time.Minute
	// offTimeout is how long the guest gets to power off: longer than the
	// 90 s systemd gives a service to stop.
	offTimeout = 2 * time.Minute
)

// Reboot powers the VM of lease id off from inside, starts it, and returns
// when it accepts an SSH login and, for a lease made with Desktop, its
// desktop session is back. It starts the domain anew in place of a reboot in the
// guest: the VM is then known to be off before anything looks for the new
// boot, and the disk password of a LUKS image can be typed. The ssh command
// of the lease stays the same. The lease stays also when the reboot fails. A
// VM that is off already only starts, so a second Reboot repairs a lease that
// an interrupted one left off. A paused or suspended VM is refused: it does
// not go off by itself.
//
// Something in the guest can block a shutdown, most often a package
// installation that a kill would leave half done, so Reboot waits for it.
// force does not.
func Reboot(e Env, id string, force bool) (Lease, error) {
	l, err := usable(e, id)
	if err != nil {
		return Lease{}, err
	}
	rec, err := Resolve(e.Dir.Images(), l.Image, l.Tier, l.Stock)
	if err != nil {
		return Lease{}, err
	}
	password, err := diskPassword(e, rec)
	if err != nil {
		return Lease{}, err
	}
	if !restartable(l.State) {
		return Lease{}, failure.New(failure.Conflict, "the VM of lease %s is %s, and werft reboot starts only a VM that runs or is off; %s", id, l.State, nextStep(l))
	}
	r := guestRun(e, l, rec)
	_, err = os.Stat(desktopFile(e, id))
	desktop := err == nil
	if l.State == virt.StateRunning.String() {
		if !force {
			if err := waitUnblocked(r); err != nil {
				return Lease{}, err
			}
		}
		if err := powerOff(r); err != nil {
			return Lease{}, err
		}
	}
	if err := waitOff(r, id); err != nil {
		return Lease{}, err
	}
	// libvirt keeps the DHCP leases of the last boot; the new boot renews
	// one or takes another.
	before, err := virt.DomainLeases(e.H, l.Domain)
	if err != nil {
		return Lease{}, failure.Wrap(failure.KindOf(err), err, "read the DHCP leases of %s; nothing changed since it went off; run werft reboot %s again", l.Domain, id)
	}
	e.printf("Booting %s", l.Domain)
	if err := e.H.StartDomain(l.Domain); err != nil {
		return Lease{}, failure.Wrap(failure.KindOf(err), err, "%s is off and did not start; run werft reboot %s again, or release it", l.Domain, id)
	}
	l.State = virt.StateRunning.String()
	err = connect(e, r, &l, rec, password, before)
	if err == nil && desktop {
		if err = (steps.WaitSession{}).Run(r); err == nil {
			err = steps.KeepAwake(r)
		}
	}
	if err != nil {
		note := ""
		if e.Ctx.Err() == nil {
			note = evidence(e, l.Domain)
		}
		return Lease{}, failure.Wrap(failure.KindOf(err), err, "%s did not come back from the reboot%s; release it with werft release %s", l.Domain, note, id)
	}
	return l, nil
}

// waitUnblocked waits until nothing in the guest of r blocks a shutdown. It
// asks logind itself: systemctl run by root obeys a block only from systemd
// 257 on, and powers an older guest off at once.
func waitUnblocked(r *pipeline.Run) error {
	var blocking string
	var failed error
	err := r.Poll(inhibitorTimeout, 5*time.Second, "something blocks the shutdown of "+r.Domain+" and did not end", func() bool {
		was := blocking
		blocking, failed = blockers(r)
		if was == "" && blocking != "" {
			r.Printf("Waiting up to %v for what blocks the shutdown of %s: %s", inhibitorTimeout, r.Domain, blocking)
		}
		return failed != nil || blocking == ""
	})
	if failed != nil {
		return failure.Wrap(failure.Failed, failed, "ask %s what blocks its shutdown; nothing changed", r.Domain)
	}
	if failure.Is(err, failure.Timeout) {
		return failure.New(failure.Timeout, "%v: %s; nothing changed; wait longer, or end it with werft reboot --force", err, blocking)
	}
	return err
}

// listInhibitors prints every inhibitor lock of the guest as JSON.
const listInhibitors = "busctl --json=short call org.freedesktop.login1 /org/freedesktop/login1 org.freedesktop.login1.Manager ListInhibitors"

// blockers names who blocks a shutdown in the guest of r, and why; empty when
// nobody does.
func blockers(r *pipeline.Run) (string, error) {
	out, err := r.Output(listInhibitors, nil)
	if err != nil {
		return "", err
	}
	// Each lock is an array: what, who, why, mode, uid, pid.
	var reply struct{ Data [][][]any }
	if err := json.Unmarshal([]byte(out), &reply); err != nil {
		return "", err
	}
	var names []string
	for _, locks := range reply.Data {
		for _, lock := range locks {
			if len(lock) < 4 {
				return "", fmt.Errorf("unexpected inhibitor %v", lock)
			}
			what, _ := lock[0].(string)
			if lock[3] == "block" && slices.Contains(strings.Split(what, ":"), "shutdown") {
				names = append(names, fmt.Sprintf("%v (%v)", lock[1], lock[2]))
			}
		}
	}
	return strings.Join(names, ", "), nil
}

// powerOff tells the guest of r to shut down.
func powerOff(r *pipeline.Run) error {
	var stderr bytes.Buffer
	err := r.Shell.Run(r.Ctx, r.Addr, "sudo -n systemctl poweroff --check-inhibitors=no", nil, &stderr, &stderr)
	if exit := new(guest.ExitError); errors.As(err, &exit) {
		return failure.New(failure.Failed, "%s refused to shut down: %s", r.Domain, guest.LastLine(stderr.String()))
	}
	// Any other error is most often the shutdown that closed the connection.
	// waitOff tells when it was not.
	if err != nil && stderr.Len() > 0 {
		r.Printf("ssh said: %s", guest.LastLine(stderr.String()))
	}
	return nil
}

// waitOff waits until the domain of r is shut off, or crashed. libvirt
// refuses a start while it still shuts down.
func waitOff(r *pipeline.Run, id string) error {
	var stateErr error
	err := r.Poll(offTimeout, time.Second, r.Domain+" did not shut down", func() bool {
		var s virt.State
		s, stateErr = r.H.DomainState(r.Domain)
		return stateErr != nil || s == virt.StateShutOff || s == virt.StateCrashed
	})
	if err == nil {
		err = stateErr
	}
	return failure.Wrap(failure.KindOf(err), err, "reboot lease %s; run werft reboot %s again, or release it", id, id)
}
