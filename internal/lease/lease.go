// Package lease gives out and takes back disposable VMs: a domain on a thin
// overlay of a stock image.
package lease

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"libvirt.org/go/libvirtxml"

	"github.com/hk9890/werft/internal/config"
	"github.com/hk9890/werft/internal/console"
	"github.com/hk9890/werft/internal/domxml"
	"github.com/hk9890/werft/internal/failure"
	"github.com/hk9890/werft/internal/guest"
	"github.com/hk9890/werft/internal/image"
	"github.com/hk9890/werft/internal/pipeline"
	"github.com/hk9890/werft/internal/secret"
	"github.com/hk9890/werft/internal/state"
	"github.com/hk9890/werft/internal/steps"
	"github.com/hk9890/werft/internal/virt"
)

const (
	// Lifetime is how long a lease lives when werft lease has no --for.
	Lifetime = 4 * time.Hour
	// MinLifetime is longer than the address and SSH waits of a start
	// together, so the reap pass of another werft run does not release a
	// lease that still boots.
	MinLifetime = 15 * time.Minute
	// MinDesktopLifetime is MinLifetime for a lease with Desktop: its
	// session and keyring waits come after the SSH wait.
	MinDesktopLifetime = 30 * time.Minute
	// MaxLifetime caps the lifetime at lease time; werft extend adds more.
	MaxLifetime = 24 * time.Hour
	// Memory is the most memory a lease without --memory gets, unless its
	// stock definition cannot be resized (capMemory): the memory of all VMs
	// is limited, so a lease takes little by default.
	Memory = 4 << 30
	// MinMemory is the least memory werft lease --memory gives a VM. It
	// catches a size given in GiB where MiB is meant.
	MinMemory = 256 << 20
	// BootTimeout is how long a lease waits for an address, and then for
	// SSH.
	BootTimeout = 5 * time.Minute
	// Namespace is the namespace of the werft metadata of a lease domain.
	Namespace = "https://github.com/hk9890/werft/lease"
	// MinPoolFree is the free space a pool must have for the overlay of a
	// new lease, which grows as the guest writes.
	MinPoolFree = 1 << 30
	// HostReserve is the host memory that leases leave to the host when
	// config.toml sets no max_vm_memory_mib.
	HostReserve = 4 << 30
)

// Lease is what an agent gets: how to reach the VM, and until when.
type Lease struct {
	ID        string    `json:"id"`
	Domain    string    `json:"domain"`
	Image     string    `json:"image"`
	Tier      string    `json:"tier"`
	Stock     string    `json:"stock"`
	Owner     string    `json:"owner"`
	State     string    `json:"state,omitempty"`
	User      string    `json:"user"`
	Address   string    `json:"address"`
	Key       string    `json:"key"`
	SSHConfig string    `json:"ssh_config"`
	SSH       string    `json:"ssh"`
	Created   time.Time `json:"created"`
	Expiry    time.Time `json:"expiry"`

	pool, overlay string
	// defined says this lease defined its domain: before that, a domain
	// of its name is another lease's.
	defined bool
	// state is the state directory of the lease: only a werft run with that
	// state directory lists, extends and reaps it.
	state string
}

// Env is what a lease runs with.
type Env struct {
	Ctx context.Context
	H   virt.Hypervisor
	Dir state.Dir
	// Prefix starts the name of every lease domain.
	Prefix string
	// MaxVMMemory is the memory, in bytes, that all VMs of the host together
	// can have when a lease starts. 0 means the memory of the host less
	// HostReserve.
	MaxVMMemory uint64
	// Shell logs in with the ssh_config at config.
	Shell func(config string) guest.Shell
	// NewKey makes an ed25519 key pair at path.
	NewKey func(path string) error
	// Global takes the global lock.
	Global func() (release func(), err error)
	// View opens a viewer on the domain; nil opens none.
	View func(domain string)
	// GuestDir is where a desktop login copies its helpers in the guest.
	GuestDir string
	// Families are the guest families of config.toml; a desktop login
	// needs the session of the family of the image.
	Families config.Families
	// Secrets and Terminal read the disk password of a LUKS stock image,
	// and the guest password of a desktop login.
	Secrets  secret.Store
	Terminal secret.Terminal
	Now      func() time.Time
	// Sleep pauses, and must not be nil: a failed boot waits with it before
	// it saves its last screen.
	Sleep func(time.Duration)
	Out   io.Writer
}

func (e Env) printf(format string, args ...any) { _, _ = fmt.Fprintf(e.Out, format+"\n", args...) }

// Options are the choices of werft lease. A zero Memory is that of the stock
// definition, capped as capMemory does; a zero CPUs keeps the value of the
// stock definition; a zero Lifetime is Lifetime.
type Options struct {
	Owner string
	// Memory is the memory of the VM in bytes.
	Memory   uint64
	CPUs     uint
	Lifetime time.Duration
	// Desktop logs the user in to the desktop and unlocks the keyring.
	Desktop bool
	// GuestPassword says where the guest password of a Desktop lease of a
	// stock image without LUKS comes from; a LUKS image gives it with its
	// disk password.
	GuestPassword secret.Spec
}

// Resolve is the stock version stock of image and tier in the images.toml
// at catalog; with stock empty, the newest one. With tier empty, the stock
// version gives the tier.
func Resolve(catalog, img, tier, stock string) (image.Record, error) {
	records, err := image.Load(catalog)
	if err != nil {
		return image.Record{}, err
	}
	if stock != "" {
		for _, r := range records {
			if r.Name != stock {
				continue
			}
			if r.Image != img {
				return image.Record{}, failure.New(failure.Usage, "stock version %s is of image %s, not of image %s", stock, r.Image, img)
			}
			if tier != "" && r.Tier != tier {
				return image.Record{}, failure.New(failure.Usage, "stock version %s is of tier %s, not of tier %s", stock, r.Tier, tier)
			}
			return r, nil
		}
		return image.Record{}, failure.New(failure.NotFound, "no stock version %s; werft images lists them", stock)
	}
	for i := len(records) - 1; i >= 0; i-- {
		if r := records[i]; r.Image == img && r.Tier == tier {
			return r, nil
		}
	}
	return image.Record{}, failure.New(failure.NotFound, "no stock image %s of tier %s; werft images lists them", img, tier)
}

// CheckLifetime refuses a lifetime that a new lease cannot have. The minimum
// protects a lease that still boots from the reap pass of another werft run.
func CheckLifetime(lifetime time.Duration, desktop bool) error {
	if lifetime < MinLifetime || lifetime > MaxLifetime {
		return failure.New(failure.Usage, "--for is a duration from 15m to 24h, such as 2h, not %v", lifetime)
	}
	if desktop && lifetime < MinDesktopLifetime {
		return failure.New(failure.Usage, "--for is at least 30m with --desktop, not %v", lifetime)
	}
	return nil
}

// Start leases a VM from the stock version rec with the options o, and
// returns when it accepts an SSH login with the lease key. A failed start
// releases what it made.
func Start(e Env, rec image.Record, o Options) (l Lease, err error) {
	if o.Lifetime == 0 {
		o.Lifetime = Lifetime
	}
	if err := CheckLifetime(o.Lifetime, o.Desktop); err != nil {
		return Lease{}, err
	}
	if rec.Domain == "" {
		return Lease{}, failure.New(failure.Unsupported, "%s has no domain definition for leases; seal %s again", rec.Name, rec.Source)
	}
	tmpl, err := domxml.Parse(rec.Domain)
	if err != nil {
		return Lease{}, failure.Wrap(failure.Failed, err, "the domain definition of %s", rec.Name)
	}
	if o.Memory == 0 {
		capMemory(tmpl)
	}
	if err := domxml.Resize(tmpl, o.Memory, o.CPUs); err != nil {
		return Lease{}, failure.Wrap(failure.Unsupported, err, "set the memory or the vCPUs of a lease of %s", rec.Name)
	}
	if o.Desktop && e.Families[rec.Family].Session == "" {
		return Lease{}, failure.New(failure.Unsupported, "%s is a %q guest, and config.toml names no desktop session for it; --desktop needs one", rec.Name, rec.Family)
	}
	if o.Desktop && rec.Systemd == guest.TCPSystemd {
		e.printf("warning: %s has systemd %d; --desktop sends the guest password over SSH to its TCP address, whose host key werft cannot check", rec.Name, rec.Systemd)
	}
	password, err := diskPassword(e, rec)
	if err != nil {
		return Lease{}, err
	}
	guestPassword := password
	if o.Desktop && !rec.LUKS {
		if guestPassword, err = desktopPassword(e, rec, o.GuestPassword); err != nil {
			return Lease{}, err
		}
	}
	l, err = reserve(e, rec, o, tmpl)
	if err != nil {
		return Lease{}, err
	}
	booted := false
	defer func() {
		if err != nil {
			note := ""
			if booted && e.Ctx.Err() == nil {
				note = evidence(e, l.Domain)
			}
			err = abandon(e, l, note, err)
		}
	}()
	e.printf("Booting %s (headless, no window)", l.Domain)
	if err = e.H.StartDomain(l.Domain); err != nil {
		return l, err
	}
	booted = true
	l.State = virt.StateRunning.String()
	if e.View != nil {
		e.View(l.Domain)
	}
	r := guestRun(e, l, rec)
	if err = connect(e, r, &l, rec, password, nil); err != nil || !o.Desktop {
		return l, err
	}
	if err := os.WriteFile(desktopFile(e, l.ID), nil, 0o600); err != nil {
		return l, failure.Wrap(failure.Failed, err, "mark lease %s as a desktop lease", l.ID)
	}
	e.printf("Logging %s in to the desktop of %s", l.User, l.Domain)
	r.SetSecret(pipeline.GuestPassword, guestPassword)
	return l, steps.Desktop(r)
}

// capMemory gives d at most the constant Memory. A d that Resize refuses keeps its size:
// --memory cannot change it either, so an error would leave no way to lease
// it.
func capMemory(d *libvirtxml.Domain) {
	if n, err := domxml.Memory(d); err == nil && n > Memory {
		_ = domxml.Resize(d, Memory, 0)
	}
}

// desktopFile is there when lease id was made with Desktop: Reboot then waits
// for the desktop again.
func desktopFile(e Env, id string) string { return filepath.Join(e.Dir.Lease(id), "desktop") }

// guestRun is a run of steps in the guest of l, a lease of rec.
func guestRun(e Env, l Lease, rec image.Record) *pipeline.Run {
	return (&pipeline.Run{
		Ctx: e.Ctx, Sleep: e.Sleep, H: e.H, Shell: e.Shell(l.SSHConfig), Out: e.Out,
		Domain: l.Domain, User: l.User, Families: e.Families, Family: rec.Family, GuestDir: e.GuestDir,
		Addr: guest.Addr{User: l.User, Host: l.ID},
	}).Init()
}

// connect brings the started lease l up to its first SSH login: it types the
// disk password of a LUKS image, finds the address, writes it to the
// ssh_config and waits for sshd. before are the DHCP leases of the domain
// before its start: none for a new domain. When the wait for sshd times out,
// the error ends with the last ssh try: "Permission denied (publickey)." means
// that the guest answered and refused the lease key.
func connect(e Env, r *pipeline.Run, l *Lease, rec image.Record, password string, before []virt.DHCPLease) (err error) {
	if rec.LUKS {
		if err := steps.TypeDiskPassword(r.Ctx, e.H, l.Domain, password, r.Sleep, e.Out); err != nil {
			return err
		}
	}
	if l.Address, err = address(e, r, l.Domain, rec.Systemd, before); err != nil {
		return err
	}
	addr := guest.Addr{User: l.User, Host: l.Address}
	if err := guest.WriteHostConfig(l.SSHConfig, l.ID, addr, l.Key); err != nil {
		return failure.Wrap(failure.Failed, err, "write %s", l.SSHConfig)
	}
	e.printf("Waiting up to %v for SSH at %s", BootTimeout, addr)
	var said string
	err = r.PollLogin(BootTimeout, "no SSH answer from "+l.Domain+" at "+l.Address, func() bool {
		var stderr bytes.Buffer
		ok := r.Shell.Run(r.Ctx, r.Addr, "true", nil, io.Discard, &stderr) == nil
		said = guest.LastLine(stderr.String())
		return ok
	})
	if failure.Is(err, failure.Timeout) && said != "" {
		err = failure.New(failure.Timeout, "%v; the last ssh try said: %s", err, said)
	}
	if rec.LUKS && failure.Is(err, failure.Timeout) && !strings.Contains(said, "Permission denied") {
		err = failure.Wrap(failure.Timeout, err, "the disk can have refused the typed password, and nothing types it twice; check the disk password of %s", rec.Image)
	}
	return err
}

// desktopPassword reads the guest password of a desktop lease of rec, an
// image without LUKS, as spec says, before the lease changes anything.
func desktopPassword(e Env, rec image.Record, spec secret.Spec) (string, error) {
	if spec.Prompt == "" {
		spec.Prompt = "Guest password of " + rec.Name
	}
	v, err := secret.Read(spec, e.Secrets, e.Terminal, func(note string) {
		e.printf("The guest password of %s %s", rec.Name, note)
	})
	if err != nil && !spec.HasStoredSource() {
		return "", failure.Wrap(failure.KindOf(err), err, "--desktop unlocks the keyring with the guest password, and no recipe names a keyring item or pass entry for it, so only a terminal gives it; add guest_password.keyring or guest_password.pass to the recipe config.toml gives %s", rec.Image)
	}
	if err != nil {
		return "", failure.Wrap(failure.KindOf(err), err, "--desktop unlocks the keyring with the guest password of %s; %s; then run the command again; do not print or ask for the password yourself", rec.Name, unlockHint(spec))
	}
	return v, nil
}

// diskPassword reads the disk password of a LUKS stock image before the
// lease changes anything: from the keyring item or the pass entry of the
// record, else at the terminal. An agent has no terminal, so its lease needs
// an unlocked keyring that holds the item, or the pass entry and an unlocked
// GPG agent; else it fails with secret_unavailable.
func diskPassword(e Env, rec image.Record) (string, error) {
	if !rec.LUKS {
		return "", nil
	}
	spec := secret.Spec{Keyring: rec.DiskPasswordKeyring, Pass: rec.DiskPasswordPass, Prompt: "Disk password of " + rec.Name}
	v, err := secret.Read(spec, e.Secrets, e.Terminal, func(note string) {
		e.printf("The disk password of %s %s", rec.Name, note)
	})
	if err != nil && !spec.HasStoredSource() {
		return "", failure.Wrap(failure.KindOf(err), err, "%s has an encrypted disk, and its record names no keyring item and no pass entry, so only a terminal gives the password; seal it again with guest_password.keyring or guest_password.pass in the recipe of %s", rec.Name, rec.Image)
	}
	if err != nil {
		return "", failure.Wrap(failure.KindOf(err), err, "%s has an encrypted disk; %s; then run the command again; do not print or ask for the password yourself", rec.Name, unlockHint(spec))
	}
	return v, console.Typeable(v)
}

// unlockHint tells an agent what the user unlocks so a lease can read the
// password that spec names.
func unlockHint(spec secret.Spec) string {
	var hints []string
	if len(spec.Keyring) > 0 {
		hints = append(hints, "the keyring gives its password only when it is unlocked and holds the item "+secret.Attributes(spec.Keyring)+"; ask the user to unlock the login keyring, for example by logging in to the desktop")
	}
	if spec.Pass != "" {
		hints = append(hints, "pass gives its password only when the GPG agent is unlocked; ask the user to unlock the password store, for example by running pass show "+spec.Pass+" once")
	}
	return strings.Join(hints, ", else ")
}

// reserve makes the lease directory with its key pair, the overlay, and the
// domain, under the global lock. The defined domain reserves the name. It
// starts the stock pool when a host reboot left it inactive. A failed
// reserve removes only what it made: until its define succeeds, a domain of
// the lease name is another lease's.
func reserve(e Env, rec image.Record, o Options, tmpl *libvirtxml.Domain) (Lease, error) {
	if err := virt.ActivatePool(e.H, rec.Pool); err != nil {
		return Lease{}, err
	}
	stockDisk, err := e.H.VolumePath(rec.Pool, rec.Disk)
	if err != nil {
		return Lease{}, err
	}
	vars, err := e.H.VolumePath(rec.Pool, rec.NVRAM)
	if err != nil {
		return Lease{}, err
	}
	info, err := e.H.VolumeInfo(rec.Pool, rec.Disk)
	if err != nil {
		return Lease{}, err
	}
	release, err := e.Global()
	if err != nil {
		return Lease{}, err
	}
	defer release()
	if err := stillThere(e.Dir.Images(), rec.Name); err != nil {
		return Lease{}, err
	}
	if err := admit(e, tmpl, rec.Pool); err != nil {
		return Lease{}, err
	}
	id := newID()
	dir := e.Dir.Lease(id)
	now := e.Now().UTC().Truncate(time.Second)
	l := Lease{
		ID: id, Domain: e.Prefix + rec.Image + "-" + rec.Tier + "-" + id,
		Image: rec.Image, Tier: rec.Tier, Stock: rec.Name, Owner: o.Owner, User: rec.User,
		Key: filepath.Join(dir, "id_ed25519"), SSHConfig: filepath.Join(dir, "ssh_config"),
		Created: now, Expiry: now.Add(o.Lifetime), pool: rec.Pool, state: string(e.Dir),
	}
	l.SSH = sshCommand(l.SSHConfig, id)
	if err := os.MkdirAll(e.Dir.Leases(), 0o700); err != nil {
		return Lease{}, failure.Wrap(failure.Failed, err, "create %s", e.Dir.Leases())
	}
	if err := os.Mkdir(dir, 0o700); err != nil {
		kind := failure.Failed
		if errors.Is(err, os.ErrExist) {
			kind = failure.Conflict
		}
		return Lease{}, failure.Wrap(kind, err, "create the lease directory")
	}
	fail := func(err error) (Lease, error) { return Lease{}, abandon(e, l, "", err) }
	if err := e.NewKey(l.Key); err != nil {
		return fail(failure.Wrap(failure.Failed, err, "create the lease key"))
	}
	pub, err := os.ReadFile(l.Key + ".pub")
	if err != nil {
		return fail(failure.Wrap(failure.Failed, err, "read the lease key"))
	}
	e.printf("Creating %s on %s", l.Domain, rec.Name)
	overlay, err := e.H.CreateVolume(rec.Pool, domxml.Overlay(l.Domain+".qcow2", info.Capacity, stockDisk))
	if err != nil {
		return fail(err)
	}
	l.overlay = overlay.Name
	key := strings.TrimSpace(string(pub))
	tcp := rec.Systemd == guest.TCPSystemd
	creds := credentials(l.Domain, rec.User, key)
	if tcp {
		creds = tcpCredentials(l.Domain, rec.User, key)
	}
	d, err := domxml.Lease(tmpl, l.Domain, stockDisk, overlay.Path, vars, metadata(l, "werft:"), creds)
	if err != nil {
		return fail(failure.Wrap(failure.Failed, err, "build the lease domain"))
	}
	if tcp {
		domxml.RemoveVsock(d)
	}
	text, err := d.Marshal()
	if err != nil {
		return fail(failure.Wrap(failure.Failed, err, "build the lease domain"))
	}
	if _, err := e.H.DefineDomain(text); err != nil {
		return fail(err)
	}
	l.defined = true
	return l, nil
}

// sshCommand is the shell command that logs in to the lease id with the
// ssh_config at config.
func sshCommand(config, id string) string {
	return "ssh -F " + guest.Word(config) + " " + id
}

// stillThere fails with not_found when the images.toml at catalog has no
// record name any more. The caller holds the global lock, so werft images
// --prune cannot delete the version between this check and the overlay.
func stillThere(catalog, name string) error {
	records, err := image.Load(catalog)
	if err != nil {
		return err
	}
	if !slices.ContainsFunc(records, func(r image.Record) bool { return r.Name == name }) {
		return failure.New(failure.NotFound, "the stock version %s is gone from %s; run werft lease again for the newest one", name, catalog)
	}
	return nil
}

// admit refuses a lease of tmpl with no_capacity when the memory committed to
// domains and the memory of the lease together exceed e.MaxVMMemory, or when
// pool has less than MinPoolFree free. The limit is never more than the host
// has. The caller holds the global lock until the lease domain is defined, so
// the next admission counts it.
func admit(e Env, tmpl *libvirtxml.Domain, pool string) error {
	need, err := domxml.Memory(tmpl)
	if err != nil {
		return failure.Wrap(failure.Failed, err, "the domain definition of the stock image")
	}
	total, err := e.H.HostTotalMemory()
	if err != nil {
		return err
	}
	held, err := committed(e.H)
	if err != nil {
		return err
	}
	limit := min(e.MaxVMMemory, total)
	if e.MaxVMMemory == 0 {
		limit = total - min(HostReserve, total)
	}
	if held > limit || need > limit-held {
		return failure.New(failure.NoCapacity, "no capacity: VMs hold %d MiB of memory, the lease needs %d MiB, and all VMs together get at most %d MiB; release a lease of yours, lease with less --memory, or wait and try again; only the user changes the limit, max_vm_memory_mib in config.toml",
			held>>20, need>>20, limit>>20)
	}
	info, err := e.H.PoolInfo(pool)
	if err != nil {
		return err
	}
	if info.Available < MinPoolFree {
		return failure.New(failure.NoCapacity, "no capacity: pool %s has %d MiB free, and a lease needs %d MiB", pool, info.Available>>20, MinPoolFree>>20)
	}
	return nil
}

// committed is the configured memory of every domain that is not shut off,
// and of every lease domain in any state: a lease that is defined but not
// started yet takes its memory when it starts. The free memory of the host
// does not count: it changes with the page cache, and a guest that has not
// touched its memory yet does not lower it. A domain that goes during the
// count holds nothing.
func committed(h virt.Hypervisor) (uint64, error) {
	domains, err := h.Domains()
	if err != nil {
		return 0, err
	}
	var sum uint64
	for _, d := range domains {
		s, err := h.DomainState(d.Name)
		if failure.Is(err, failure.NotFound) {
			continue
		}
		if err != nil {
			return 0, err
		}
		if s == virt.StateShutOff {
			_, err := h.DomainMetadata(d.Name, Namespace)
			if failure.Is(err, failure.NotFound) {
				continue
			}
			if err != nil {
				return 0, err
			}
		}
		text, err := h.DomainXML(d.Name, true)
		if failure.Is(err, failure.NotFound) {
			continue
		}
		if err != nil {
			return 0, err
		}
		dom, err := domxml.Parse(text)
		if err != nil {
			return 0, failure.Wrap(failure.Failed, err, "the definition of %s", d.Name)
		}
		n, err := domxml.Memory(dom)
		if err != nil {
			return 0, failure.Wrap(failure.Failed, err, "the memory of %s", d.Name)
		}
		sum += n
	}
	return sum, nil
}

// address is vsock/<cid> when the guest has SSH over AF_VSOCK, else the IPv4
// DHCP lease of its MAC that the guest took or renewed after before was
// read: libvirt keeps the leases of an earlier boot. Known limit: a lease or
// seal keeps trying the address it found first for a guest that takes a
// second one during boot.
func address(e Env, r *pipeline.Run, domain string, systemd int, before []virt.DHCPLease) (string, error) {
	if systemd >= guest.VsockSystemd {
		return virt.VsockAddress(e.H, domain)
	}
	e.printf("Waiting up to %v for a DHCP lease of %s", BootTimeout, domain)
	var ip string
	err := r.Poll(BootTimeout, 2*time.Second, "no DHCP lease for "+domain, func() bool {
		if now, err := virt.DomainLeases(e.H, domain); err == nil {
			ip = virt.CurrentIP(virt.NewLeases(before, now))
		}
		return ip != ""
	})
	return ip, err
}

// abandon releases a lease whose start failed, and keeps the kind of cause.
// note, empty or starting with "; ", follows "did not start" in the error.
// werft release finds a lease only through its domain, so an overlay left
// without a domain gets the command that deletes it.
func abandon(e Env, l Lease, note string, cause error) error {
	domain := ""
	if l.defined {
		domain = l.Domain
	}
	err := remove(e.H, domain, l.pool, l.overlay, e.Dir.Lease(l.ID))
	var left *overlayError
	if errors.As(err, &left) {
		if _, derr := e.H.Domain(l.Domain); !l.defined || failure.Is(derr, failure.NotFound) {
			return failure.Wrap(failure.KindOf(cause), cause, "%s did not start%s; delete its overlay with virsh -c qemu:///system vol-delete --pool %s %s: %v", l.Domain, note, left.pool, left.volume, err)
		}
	}
	if err != nil && !l.defined {
		return failure.Wrap(failure.KindOf(cause), cause, "%s did not start%s; remove the lease directory %s by hand: %v", l.Domain, note, e.Dir.Lease(l.ID), err)
	}
	if err != nil {
		return failure.Wrap(failure.KindOf(cause), cause, "%s did not start%s; remove what is left with werft release %s: %v", l.Domain, note, l.ID, err)
	}
	return failure.Wrap(failure.KindOf(cause), cause, "%s did not start%s; it is released", l.Domain, note)
}

// metadata is the werft element of a lease domain: owner, created, expiry,
// stock version and state directory. With prefix "werft:" it declares the namespace, for a
// domain definition. With prefix "" it has none, as SetDomainMetadata
// wants: libvirt adds the namespace and refuses an element that declares
// its prefix already.
func metadata(l Lease, prefix string) string {
	var b strings.Builder
	if prefix == "" {
		b.WriteString("<lease>")
	} else {
		fmt.Fprintf(&b, "<%slease xmlns:%s=%q>", prefix, strings.TrimSuffix(prefix, ":"), Namespace)
	}
	for _, f := range [][2]string{
		{"owner", l.Owner}, {"created", l.Created.Format(time.RFC3339)},
		{"expiry", l.Expiry.Format(time.RFC3339)}, {"stock", l.Stock}, {"state", l.state},
	} {
		b.WriteString("<" + prefix + f[0] + ">")
		_ = xml.EscapeText(&b, []byte(f[1]))
		b.WriteString("</" + prefix + f[0] + ">")
	}
	b.WriteString("</" + prefix + "lease>")
	return b.String()
}

// credentials give the lease its hostname, a new machine-id, and the lease
// key for user: over vsock for every user through systemd-ssh-generator,
// and over TCP in the authorized_keys of user. systemd-tmpfiles appends it
// there from werft.ssh.authorized_keys, which its service imports only with
// the drop-in. Known limits: the key line is appended again at each boot, and
// the home of user is assumed to be /home/<user>.
func credentials(hostname, user, pub string) []domxml.Credential {
	home := "/home/" + user
	tmpfiles := fmt.Sprintf("d %[1]s/.ssh 0700 %[2]s %[2]s -\nf %[1]s/.ssh/authorized_keys 0600 %[2]s %[2]s -\nw+^ %[1]s/.ssh/authorized_keys - - - - werft.ssh.authorized_keys\n", home, user)
	return []domxml.Credential{
		{Name: "system.hostname", Value: []byte(hostname)},
		{Name: "system.machine_id", Value: []byte(newMachineID())},
		{Name: "ssh.ephemeral-authorized_keys-all", Value: []byte(pub + "\n")},
		{Name: "werft.ssh.authorized_keys", Value: []byte("\n" + pub + "\n")},
		{Name: "tmpfiles.extra", Value: []byte(tmpfiles)},
		{Name: "systemd.unit-dropin.systemd-tmpfiles-setup.service", Value: []byte("[Service]\nImportCredential=werft.*\n")},
	}
}

// tcpCredentials are the credentials of a systemd 255 guest, which reads
// system.machine_id and imports tmpfiles.extra, and ignores system.hostname
// and unit drop-ins. The tmpfiles lines carry the hostname and the lease key
// inline. Known limits: /etc/hosts and authorized_keys get a new line at each
// boot, and a name set with hostnamectl does not stay in the kernel after a
// reboot.
func tcpCredentials(hostname, user, pub string) []domxml.Credential {
	encode := base64.StdEncoding.EncodeToString
	home := "/home/" + user
	tmpfiles := strings.Join([]string{
		"f~ /etc/hostname 0644 root root - " + encode([]byte(hostname+"\n")),
		"w~ /proc/sys/kernel/hostname - - - - " + encode([]byte(hostname)),
		"w+~ /etc/hosts - - - - " + encode([]byte("\n127.0.1.1\t"+hostname+"\n")),
		fmt.Sprintf("d %s/.ssh 0700 %s %s -", home, user, user),
		fmt.Sprintf("f %s/.ssh/authorized_keys 0600 %s %s -", home, user, user),
		fmt.Sprintf("w+~ %s/.ssh/authorized_keys - - - - %s", home, encode([]byte("\n"+pub+"\n"))),
	}, "\n") + "\n"
	return []domxml.Credential{
		{Name: "system.machine_id", Value: []byte(newMachineID())},
		{Name: "tmpfiles.extra", Value: []byte(tmpfiles)},
	}
}

const idAlphabet = "abcdefghijklmnopqrstuvwxyz0123456789"

var idPattern = regexp.MustCompile(`^[a-z0-9]{6}$`)

// newID is 6 random characters of idAlphabet. Tests replace it.
var newID = func() string {
	b := make([]byte, 6)
	_, _ = rand.Read(b)
	for i := range b {
		b[i] = idAlphabet[int(b[i])%len(idAlphabet)]
	}
	return string(b)
}

// newMachineID is a machine-id of the lease's own: guests with one machine-id
// send one DHCP DUID and get one IP.
func newMachineID() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

// Release destroys the lease id: its domain with its NVRAM, its overlay and
// its lease directory. It acts only on a domain with werft lease metadata.
// Each step accepts "already gone", so a second release, or one after a
// half-done release, succeeds. It returns the domain it released, empty
// when there was none.
func Release(e Env, id string) (string, error) {
	if !idPattern.MatchString(id) {
		return "", failure.New(failure.Usage, "%q is no lease id: werft lease prints one, 6 letters and digits", id)
	}
	name, err := find(e, id)
	if err != nil {
		return "", err
	}
	var pool, overlay string
	if name != "" {
		if pool, overlay, err = overlayOf(e.H, name); err != nil {
			return "", err
		}
	}
	if err := remove(e.H, name, pool, overlay, e.Dir.Lease(id)); err != nil {
		return name, failure.Wrap(failure.Failed, err, "release %s", id)
	}
	return name, nil
}

// Released is one lease that a release by owner destroyed.
type Released struct {
	ID     string `json:"id"`
	Domain string `json:"domain"`
}

// ReleaseOwner releases every lease with the owner that List would list,
// as Release does, and prints each one it released. Like Reap, it reads no
// domain state, goes on after a failure, and names every failure.
func ReleaseOwner(e Env, owner string) ([]Released, error) {
	all, err := scan(e)
	if err != nil {
		return nil, err
	}
	released := []Released{}
	var errs []error
	for _, f := range all {
		if f.owner == foreign || f.Owner != owner {
			continue
		}
		if err := releaseDomain(e, f.Domain, e.Dir.Lease(f.ID)); err != nil {
			errs = append(errs, err)
			continue
		}
		e.printf("Released %s: lease %s of owner %s", f.Domain, f.ID, owner)
		released = append(released, Released{ID: f.ID, Domain: f.Domain})
	}
	if len(errs) > 0 {
		return released, failure.Wrap(failure.Failed, errors.Join(errs...), "release --owner %s", owner)
	}
	return released, nil
}

// find is the lease domain of id, empty when there is none.
func find(e Env, id string) (string, error) {
	domains, err := e.H.Domains()
	if err != nil {
		return "", err
	}
	for _, d := range domains {
		if !strings.HasPrefix(d.Name, e.Prefix) || !strings.HasSuffix(d.Name, "-"+id) {
			continue
		}
		_, err := e.H.DomainMetadata(d.Name, Namespace)
		if failure.Is(err, failure.NotFound) {
			continue
		}
		if err != nil {
			return "", err
		}
		return d.Name, nil
	}
	return "", nil
}

// overlayOf is the pool and volume of the one disk of the lease domain.
// libvirt finds a volume by its path only in an active pool, and the domain
// is the only record of its overlay. So when no active pool lists the disk,
// overlayOf starts the pool that covers its directory and looks again. The
// disk has no volume only when no pool covers its directory, or when the
// active pool does not list it.
func overlayOf(h virt.Hypervisor, name string) (pool, volume string, err error) {
	text, err := h.DomainXML(name, true)
	if err != nil {
		return "", "", err
	}
	d, err := domxml.Parse(text)
	if err != nil {
		return "", "", err
	}
	for _, disk := range domxml.Disks(d) {
		if disk.Source == "" {
			continue
		}
		pool, volume, err = h.VolumeByPath(disk.Source)
		if !failure.Is(err, failure.NotFound) {
			return pool, volume, err
		}
		covering, err := virt.PoolAt(h, filepath.Dir(disk.Source))
		if err != nil || covering == "" {
			return "", "", err
		}
		if err := virt.ActivatePool(h, covering); err != nil {
			return "", "", failure.Wrap(failure.KindOf(err), err, "pool %s holds the overlay of %s and does not start; start it with virsh -c qemu:///system pool-start %s, then release again", covering, name, covering)
		}
		pool, volume, err = h.VolumeByPath(disk.Source)
		if failure.Is(err, failure.NotFound) {
			return "", "", nil
		}
		return pool, volume, err
	}
	return "", "", nil
}

// remove destroys the domain, deletes the overlay, undefines the domain
// with its NVRAM, and removes the lease directory. When the destroy fails,
// the VM can still run: remove changes nothing more, because undefine makes
// a running domain transient, which has no lease metadata, and no werft
// command finds it again. The domain is the only way to find the overlay
// again, so when the overlay delete fails, remove keeps the domain and the
// directory. In both cases a second release tries again. Else it tries
// every step and names those that failed.
func remove(h virt.Hypervisor, name, pool, overlay, dir string) error {
	var errs []error
	gone := func(err error) bool { return err == nil || failure.Is(err, failure.NotFound) }
	if name != "" {
		if err := h.DestroyDomain(name); !gone(err) && !failure.Is(err, failure.Conflict) {
			return fmt.Errorf("destroy %s: %w", name, err)
		}
	}
	if overlay != "" {
		if err := h.DeleteVolume(pool, overlay); !gone(err) {
			return errors.Join(append(errs, &overlayError{pool: pool, volume: overlay, err: err})...)
		}
	}
	if name != "" {
		if err := h.UndefineDomain(name, virt.UndefineNVRAM|virt.UndefineSnapshots); !gone(err) {
			errs = append(errs, fmt.Errorf("undefine %s: %w", name, err))
		}
	}
	if err := os.RemoveAll(dir); err != nil {
		errs = append(errs, fmt.Errorf("remove %s: %w", dir, err))
	}
	return errors.Join(errs...)
}

// overlayError is an overlay that remove could not delete.
type overlayError struct {
	pool, volume string
	err          error
}

func (o *overlayError) Error() string {
	return fmt.Sprintf("delete volume %s in pool %s: %v", o.volume, o.pool, o.err)
}

func (o *overlayError) Unwrap() error { return o.err }
