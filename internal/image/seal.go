package image

import (
	"bytes"
	"context"
	"encoding/base64"
	"fmt"
	"io"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"libvirt.org/go/libvirtxml"

	"github.com/hk9890/werft/internal/config"
	"github.com/hk9890/werft/internal/console"
	"github.com/hk9890/werft/internal/domxml"
	"github.com/hk9890/werft/internal/failure"
	"github.com/hk9890/werft/internal/guest"
	"github.com/hk9890/werft/internal/guest/assets"
	"github.com/hk9890/werft/internal/pipeline"
	"github.com/hk9890/werft/internal/resetpoint"
	"github.com/hk9890/werft/internal/secret"
	"github.com/hk9890/werft/internal/steps"
	"github.com/hk9890/werft/internal/virt"
)

const (
	// Plain is the tier of a stock image from the provision-base reset
	// point of a build VM: the vendor install, prepared for SSH access.
	Plain = "plain"
	// Full is the tier of a stock image from the clean reset point of the
	// -full build VM: the state after the bootstrap, secrets included.
	Full = "full"
)

const (
	bootTimeout     = 3 * time.Minute
	shutdownTimeout = 2 * time.Minute
)

// hostKeyDropin makes sshd in the vsock instances of systemd-ssh-generator
// create missing host keys, for the boot of the temporary domain: a copy of
// a cloud image has none.
var hostKeyDropin = []byte("[Service]\nExecStartPre=/usr/bin/ssh-keygen -A\n")

// Seal is a checked plan to make a stock version from a reset point of a
// build VM.
type Seal struct {
	BuildVM string
	Label   string
	Image   string
	Tier    string
	// LUKS is set when the disk of the reset point asks for a password at
	// boot: the seal types it in the temporary domain.
	LUKS bool
	// DeletesBuildVM is set when Run deletes the build VM after the seal: a
	// -full build VM that provision can make again, because the build VM of the
	// image exists.
	DeletesBuildVM bool

	domain    *libvirtxml.Domain
	disk      domxml.Disk
	nvramPool string
	nvram     string
	nvramPath string
	// systemdRecorded tells whether the reset point records the systemd
	// version of the guest, so Plan could check it.
	systemdRecorded bool
	// tcp is set when the reset point records systemd 255: the seal logs in
	// as root at the DHCP address, because that guest has no SSH over vsock.
	// Known limit: tcp with LUKS is not proven. No encrypted systemd 255 build
	// VM was sealed or leased.
	tcp bool
}

// Plan checks that the build VM can be sealed from label now, and changes
// nothing. The provision-base reset point of a build VM gives the plain
// tier; the clean reset point of its -full build VM gives the full tier.
func Plan(h virt.Hypervisor, buildVM, label string) (*Seal, error) {
	img, tier, err := tierOf(buildVM, label)
	if err != nil {
		return nil, err
	}
	if err := resetpoint.CheckRevert(h, buildVM, label); err != nil {
		return nil, err
	}
	// The revert replaces the definition of the build VM with the one the
	// reset point holds, so the checks read that one, its systemd line
	// included; virsh snapshot-dumpxml shows it.
	d, err := resetpoint.Definition(h, buildVM, label)
	if err != nil {
		return nil, err
	}
	s := &Seal{BuildVM: buildVM, Label: label, Image: img, Tier: tier}
	if err := s.inspect(h, d); err != nil {
		return nil, err
	}
	if tier == Full {
		_, err := h.Domain(img)
		if err != nil && !failure.Is(err, failure.NotFound) {
			return nil, err
		}
		s.DeletesBuildVM = err == nil
	}
	return s, nil
}

// tierOf is the image and tier that the label of the build VM gives.
func tierOf(buildVM, label string) (img, tier string, err error) {
	base, full := strings.CutSuffix(buildVM, resetpoint.FullSuffix)
	switch {
	case !full && label == resetpoint.ProvisionBase:
		return buildVM, Plain, nil
	case full && base != "" && label == resetpoint.Clean:
		return base, Full, nil
	}
	return "", "", failure.New(failure.Usage, "seal makes the %s tier from the reset point '%s' of a build VM, and the %s tier from the reset point '%s' of its %s build VM",
		Plain, resetpoint.ProvisionBase, Full, resetpoint.Clean, resetpoint.FullSuffix)
}

// reread reads the definition of the build VM after the revert, for the
// values Run uses. It must agree with the reset point Plan checked.
func (s *Seal) reread(h virt.Hypervisor) error {
	text, err := h.DomainXML(s.BuildVM, true)
	if err != nil {
		return err
	}
	d, err := domxml.Parse(text)
	if err != nil {
		return err
	}
	planned := *s
	if err := s.inspect(h, d); err != nil {
		return failure.Wrap(failure.Failed, err, "%s after the revert to '%s' differs from the reset point", s.BuildVM, s.Label)
	}
	if s.disk != planned.disk || s.nvramPath != planned.nvramPath || s.nvram != planned.nvram ||
		(planned.nvramPool != "" && s.nvramPool != planned.nvramPool) {
		return failure.New(failure.Failed, "%s after the revert to '%s' has another disk or NVRAM than the reset point; nothing is copied", s.BuildVM, s.Label)
	}
	if s.LUKS != planned.LUKS {
		return failure.New(failure.Failed, "%s after the revert to '%s' differs from the reset point in its LUKS marker; nothing is copied", s.BuildVM, s.Label)
	}
	if s.tcp != planned.tcp {
		return failure.New(failure.Failed, "%s after the revert to '%s' differs from the reset point in its systemd line; nothing is copied", s.BuildVM, s.Label)
	}
	return nil
}

// inspect reads the one writable disk and the NVRAM of the definition d of
// the build VM, and changes nothing.
func (s *Seal) inspect(h virt.Hypervisor, d *libvirtxml.Domain) error {
	v, ok := domxml.SystemdOf(domxml.Description(d))
	s.systemdRecorded = ok
	if ok && v < guest.TCPSystemd {
		return failure.New(failure.Unsupported, "the guest of %s at '%s' has systemd %d; seal needs systemd %d or later",
			s.BuildVM, s.Label, v, guest.TCPSystemd)
	}
	s.tcp = ok && v == guest.TCPSystemd
	if s.tcp && !slices.ContainsFunc(domxml.Interfaces(d), func(i domxml.Interface) bool { return i.Network != "" }) {
		return failure.New(failure.Unsupported, "the guest of %s at '%s' has systemd %d and no interface on a libvirt network; seal reaches it at its libvirt DHCP lease",
			s.BuildVM, s.Label, v)
	}
	disk, err := onlyDisk(h, d)
	if err != nil {
		return err
	}
	nv, ok := domxml.NVRAMOf(d)
	if !ok || nv.Path == "" {
		return failure.New(failure.Unsupported, "%s has no UEFI NVRAM; a stock image is a disk and its NVRAM", s.BuildVM)
	}
	pool, vol, err := virt.FindNVRAM(h, nv.Path)
	if err != nil {
		return failure.Wrap(failure.KindOf(err), err, "NVRAM %s of %s is in no storage pool", nv.Path, s.BuildVM)
	}
	s.domain, s.disk, s.nvramPath, s.nvramPool, s.nvram = d, disk, nv.Path, pool, vol
	s.LUKS = domxml.HasLUKSMarker(domxml.Description(d))
	return nil
}

// onlyDisk is the one writable disk of d, with its pool and volume. A stock
// image is one disk; a read-only one, such as an installer ISO, stays out.
func onlyDisk(h virt.Hypervisor, d *libvirtxml.Domain) (domxml.Disk, error) {
	disks := domxml.WritableDisks(d)
	if len(disks) != 1 {
		return domxml.Disk{}, failure.New(failure.Unsupported, "%s has %d writable disks; a stock image has one", d.Name, len(disks))
	}
	return virt.LocateDisk(h, d.Name, disks[0])
}

// Env is what a seal runs with.
type Env struct {
	Ctx context.Context
	H   virt.Hypervisor
	// Shell logs in as root with the private half of Key.
	Shell guest.Shell
	Key   string
	// Pool at PoolPath gets the stock volumes.
	Pool     string
	PoolPath string
	// Catalog is the images.toml the record goes to.
	Catalog string
	// User is the image's own user; WerftKey is the public werft key
	// prepare installed for it, or empty.
	User     string
	WerftKey string
	// Families are the guest families of config.toml; the seal records the
	// one the guest matches.
	Families config.Families
	// Global takes the global lock.
	Global func() (release func(), err error)
	// DiskPassword says where the disk password of a LUKS build VM comes
	// from; Secrets and Terminal read it.
	DiskPassword secret.Spec
	Secrets      secret.Store
	Terminal     secret.Terminal
	Now          func() time.Time
	Sleep        func(time.Duration)
	Out          io.Writer
}

func (e Env) printf(format string, args ...any) { _, _ = fmt.Fprintf(e.Out, format+"\n", args...) }

// Run resets the build VM to the label, reserves the stock name with a
// temporary domain on the stock volumes, copies disk and NVRAM into them,
// seals them in the temporary domain, and writes the record. A failed run
// removes the temporary domain and the volumes, and names what it could not
// remove. With DeletesBuildVM, Run deletes the build VM after the record is
// written.
func (s *Seal) Run(e Env) (rec Record, err error) {
	if err := Writable(e.Catalog); err != nil {
		return Record{}, err
	}
	password, err := s.diskPassword(e)
	if err != nil {
		return Record{}, err
	}
	e.printf("Resetting %s to '%s'", s.BuildVM, s.Label)
	if err := resetpoint.Revert(e.H, s.BuildVM, s.Label); err != nil {
		return Record{}, err
	}
	if err := s.reread(e.H); err != nil {
		return Record{}, err
	}
	if s.nvramPool == "" {
		if s.nvramPool, s.nvram, err = virt.NVRAMVolume(e.H, s.nvramPath); err != nil {
			return Record{}, failure.Wrap(failure.KindOf(err), err, "NVRAM %s of %s is in no storage pool", s.nvramPath, s.BuildVM)
		}
	}
	writes, err := virt.LastWrites(e.H, s.BuildVM)
	if err != nil {
		return Record{}, err
	}
	if err := virt.EnsurePool(e.H, e.Pool, e.PoolPath); err != nil {
		return Record{}, err
	}
	rec, err = s.reserve(e)
	if err != nil {
		return Record{}, err
	}
	defer func() {
		if err != nil {
			err = remove(e, rec, err)
		}
	}()
	if err = s.copyVolumes(e, rec); err != nil {
		return rec, err
	}
	if err = s.seal(e, &rec, password); err != nil {
		return rec, err
	}
	if err = e.H.UndefineDomain(rec.Name, virt.UndefineKeepNVRAM); err != nil {
		return rec, err
	}
	if err = record(e, rec); err != nil {
		return rec, err
	}
	if s.DeletesBuildVM {
		s.removeBuildVM(e, writes)
	}
	return rec, nil
}

// record adds rec to the catalog under the global lock.
func record(e Env, rec Record) error {
	release, err := e.Global()
	if err != nil {
		return err
	}
	defer release()
	if err := add(e.Catalog, rec); err != nil {
		return failure.Wrap(failure.KindOf(err), err, "write %s", e.Catalog)
	}
	return nil
}

// removeBuildVM deletes the sealed -full build VM: the stock image holds the
// same disk, and provision makes the VM again. The VM stays after an interrupt,
// and when it runs or ran since the revert: writes is virt.LastWrites from then.
// A VM that stays is a warning, because the stock image is complete.
func (s *Seal) removeBuildVM(e Env, writes string) {
	if err := s.checkUnused(e, writes); err != nil {
		e.printf("warning: %s is sealed and stays: %v", s.BuildVM, err)
		return
	}
	e.printf("Deleting %s; the stock image holds its result", s.BuildVM)
	if err := steps.RemoveClone(e.H, s.BuildVM); err != nil {
		e.printf("warning: %s is sealed, but not fully deleted: %v", s.BuildVM, err)
	}
}

func (s *Seal) checkUnused(e Env, writes string) error {
	if err := e.Ctx.Err(); err != nil {
		return failure.Wrap(failure.Failed, err, "interrupted")
	}
	state, err := e.H.DomainState(s.BuildVM)
	if err != nil {
		return err
	}
	if state != virt.StateShutOff {
		return failure.New(failure.Conflict, "it is %s", state)
	}
	now, err := virt.LastWrites(e.H, s.BuildVM)
	if err == nil && now != writes {
		err = failure.New(failure.Conflict, "it ran during the seal")
	}
	return err
}

// diskPassword reads the disk password of a LUKS build VM, before anything
// changes; empty when the disk asks for none. Without a keyring item or
// pass entry that gives it, and without a terminal, it fails with
// secret_unavailable.
func (s *Seal) diskPassword(e Env) (string, error) {
	if !s.LUKS {
		return "", nil
	}
	v, err := secret.Read(e.DiskPassword, e.Secrets, e.Terminal, func(note string) {
		e.printf("The disk password of %s %s", s.BuildVM, note)
	})
	if err != nil {
		return "", failure.Wrap(failure.KindOf(err), err, "the disk of %s asks for a password at boot; seal reads it from guest_password.keyring or guest_password.pass of its recipe, else at a terminal", s.BuildVM)
	}
	return v, console.Typeable(v)
}

// remove undoes a failed run: the temporary domain and the stock volumes.
// It keeps the kind of cause and names what is left. When the destroy
// fails, the domain can still run on the volumes, so remove keeps them.
func remove(e Env, rec Record, cause error) error {
	var left []string
	volumes := []string{rec.Disk, rec.NVRAM}
	if err := e.H.DestroyDomain(rec.Name); err != nil && !failure.Is(err, failure.Conflict) && !failure.Is(err, failure.NotFound) {
		left = append(left, fmt.Sprintf("domain %s (destroy: %v)", rec.Name, err))
		for _, v := range volumes {
			left = append(left, fmt.Sprintf("volume %s in pool %s (kept: the domain can still run on it)", v, rec.Pool))
		}
	} else {
		if err := e.H.UndefineDomain(rec.Name, virt.UndefineKeepNVRAM); err != nil && !failure.Is(err, failure.NotFound) {
			left = append(left, fmt.Sprintf("domain %s (undefine: %v)", rec.Name, err))
		}
		for _, v := range volumes {
			if err := e.H.DeleteVolume(rec.Pool, v); err != nil && !failure.Is(err, failure.NotFound) {
				left = append(left, fmt.Sprintf("volume %s in pool %s (delete: %v)", v, rec.Pool, err))
			}
		}
	}
	if len(left) > 0 {
		return failure.Wrap(failure.KindOf(cause), cause, "%s is not sealed; remove what is left by hand: %s", rec.Name, strings.Join(left, "; "))
	}
	return failure.Wrap(failure.KindOf(cause), cause, "%s is not sealed, and its domain and volumes are removed", rec.Name)
}

// reserve picks the stock name and defines the temporary domain under it,
// on the stock volumes copyVolumes makes. It holds the global lock, so two
// seals of one day take two names. The copy runs without the lock, because
// the domain holds the name.
func (s *Seal) reserve(e Env) (Record, error) {
	release, err := e.Global()
	if err != nil {
		return Record{}, err
	}
	defer release()
	c, err := load(e.Catalog)
	if err != nil {
		return Record{}, err
	}
	if err := c.writable(e.Catalog); err != nil {
		return Record{}, err
	}
	volumes, err := e.H.Volumes(e.Pool)
	if err != nil {
		return Record{}, err
	}
	dir, err := poolPath(e.H, e.Pool)
	if err != nil {
		return Record{}, err
	}
	now := e.Now().UTC()
	name, version := nextName(s.Image, s.Tier, now, c.held(), func(name string) bool {
		_, err := e.H.Domain(name)
		return err == nil || slices.Contains(volumes, name+".qcow2") || slices.Contains(volumes, name+"_VARS.qcow2")
	})
	rec := Record{
		Name: name, Image: s.Image, Tier: s.Tier, Version: version, Date: now.Truncate(time.Second),
		Source: s.BuildVM, Label: s.Label, Pool: e.Pool, Disk: name + ".qcow2", NVRAM: name + "_VARS.qcow2", User: e.User,
	}
	if s.LUKS {
		rec.LUKS, rec.DiskPasswordKeyring, rec.DiskPasswordPass = true, e.DiskPassword.Keyring, e.DiskPassword.Pass
	}
	if rec.Domain, err = s.defineTemporary(e, rec, dir); err != nil {
		return Record{}, err
	}
	return rec, nil
}

func poolPath(h virt.Hypervisor, name string) (string, error) {
	pools, err := h.Pools()
	if err != nil {
		return "", err
	}
	i := slices.IndexFunc(pools, func(p virt.Pool) bool { return p.Name == name })
	if i < 0 {
		return "", failure.New(failure.NotFound, "no storage pool %s", name)
	}
	return pools[i].Path, nil
}

// copyVolumes copies disk and NVRAM of the build VM to the stock volumes.
func (s *Seal) copyVolumes(e Env, rec Record) error {
	e.printf("Copying the disk and NVRAM of %s to %s in pool %s", s.BuildVM, rec.Name, e.Pool)
	info, err := e.H.VolumeInfo(s.disk.Pool, s.disk.Volume)
	if err != nil {
		return err
	}
	if _, err := e.H.CreateVolumeFrom(e.Pool, domxml.Volume(rec.Disk, info.Capacity, "qcow2"), s.disk.Pool, s.disk.Volume); err != nil {
		return err
	}
	_, err = e.H.CreateVolumeFrom(e.Pool, domxml.Volume(rec.NVRAM, 0, "qcow2"), s.nvramPool, s.nvram)
	return err
}

// defineTemporary defines the domain the seal boots: the build VM on the
// stock volumes in dir, with the key of Env as the only credentials for root
// login. It has a vsock device, except on a systemd 255 guest. It returns the
// definition before the credentials, which leases of the image start from.
func (s *Seal) defineTemporary(e Env, rec Record, dir string) (template string, err error) {
	d, err := domxml.Clone(s.domain, rec.Name, map[string]string{s.disk.Target: filepath.Join(dir, rec.Disk)}, filepath.Join(dir, rec.NVRAM))
	if err != nil {
		return "", err
	}
	if s.tcp {
		domxml.RemoveVsock(d)
	} else {
		domxml.EnsureVsock(d)
	}
	domxml.SetCredentials(d, nil)
	if template, err = d.Marshal(); err != nil {
		return "", err
	}
	domxml.SetCredentials(d, s.loginCredentials(e.Key))
	text, err := d.Marshal()
	if err != nil {
		return "", err
	}
	_, err = e.H.DefineDomain(text)
	return template, err
}

// loginCredentials let the run key log in as root on the temporary domain.
// systemd 255 imports only tmpfiles.extra of these, so the key goes inline.
func (s *Seal) loginCredentials(key string) []domxml.Credential {
	if !s.tcp {
		return []domxml.Credential{
			{Name: "ssh.ephemeral-authorized_keys-all", Value: []byte(key + "\n")},
			{Name: "systemd.unit-dropin.sshd-vsock@.service", Value: hostKeyDropin},
		}
	}
	line := base64.StdEncoding.EncodeToString([]byte("\n" + key + "\n"))
	tmpfiles := "d /root/.ssh 0700 root root -\n" +
		"f /root/.ssh/authorized_keys 0600 root root -\n" +
		"w+~ /root/.ssh/authorized_keys - - - - " + line + "\n"
	return []domxml.Credential{{Name: "tmpfiles.extra", Value: []byte(tmpfiles)}}
}

// seal boots the temporary domain and runs the seal script as root. The
// script deletes the SSH host keys and then powers the guest off by itself:
// a new SSH login would start an sshd whose drop-in makes new host keys, and
// every lease of the image would share them. It fills in the guest facts of
// rec.
func (s *Seal) seal(e Env, rec *Record, password string) error {
	r := (&pipeline.Run{Ctx: e.Ctx, Sleep: e.Sleep}).Init()
	e.printf("Booting %s to seal it (headless, no window)", rec.Name)
	if err := e.H.StartDomain(rec.Name); err != nil {
		return err
	}
	if s.LUKS {
		if err := steps.TypeDiskPassword(r.Ctx, e.H, rec.Name, password, r.Sleep, e.Out); err != nil {
			return err
		}
	}
	var said string
	addr, err := s.rootAddr(e, r, rec.Name)
	if err != nil && !s.tcp {
		return err
	}
	if err == nil {
		err = r.PollLogin(bootTimeout, "no SSH answer from "+rec.Name+" at "+addr.Host, func() bool {
			var stderr bytes.Buffer
			ok := e.Shell.Run(r.Ctx, addr, "true", nil, io.Discard, &stderr) == nil
			said = guest.LastLine(stderr.String())
			return ok
		})
		if failure.Is(err, failure.Timeout) && said != "" {
			err = failure.New(failure.Timeout, "%v; the last ssh try said: %s", err, said)
		}
		if s.tcp && failure.Is(err, failure.Timeout) {
			err = failure.Wrap(failure.Timeout, err, "a systemd 255 guest must allow root key login (PermitRootLogin) and hold SSH host keys at the reset point '%s' of %s", s.Label, s.BuildVM)
		}
	}
	if failure.Is(err, failure.Timeout) && !s.systemdRecorded {
		err = failure.Wrap(failure.Timeout, err, "the reset point '%s' of %s records no systemd version; %s, so seal can check it before the copy",
			s.Label, s.BuildVM, s.recordSystemd())
	}
	if s.LUKS && failure.Is(err, failure.Timeout) && !strings.Contains(said, "Permission denied") {
		err = failure.Wrap(failure.Timeout, err, "the disk can have refused the typed password, and nothing types it twice; check the disk password of %s", s.BuildVM)
	}
	if err != nil {
		return err
	}
	if rec.Family, err = e.Families.Detect(func(cmd string) (bool, error) {
		held, err := guest.Holds(e.Shell.Run(r.Ctx, addr, cmd, nil, io.Discard, io.Discard))
		if err != nil {
			return false, failure.Wrap(failure.Failed, err, "could not run the family probes in %s", rec.Name)
		}
		return held, nil
	}); err != nil {
		return err
	}
	e.printf("Removing the machine-id, hostname and SSH host keys of %s; it powers off after", rec.Name)
	var out bytes.Buffer
	if err := e.Shell.Run(r.Ctx, addr, s.script(e), nil, &out, e.Out); err != nil {
		return failure.Wrap(failure.Failed, err, "the seal script failed in %s", rec.Name)
	}
	if rec.Systemd, err = systemdFact(out.String()); err != nil {
		return err
	}
	var stateErr error
	err = r.Poll(shutdownTimeout, 2*time.Second, rec.Name+" did not power off", func() bool {
		var state virt.State
		state, stateErr = e.H.DomainState(rec.Name)
		return stateErr != nil || state == virt.StateShutOff
	})
	if stateErr != nil {
		return failure.Wrap(failure.KindOf(stateErr), stateErr, "could not read the state of %s while it powers off", rec.Name)
	}
	return err
}

// recordSystemd is how the user makes the reset point record the systemd
// version. prepare refuses a -full build VM, which provision makes again.
func (s *Seal) recordSystemd() string {
	if s.Tier == Full {
		return fmt.Sprintf("run werft provision %s with a detect-guest step in its recipe", s.Image)
	}
	return fmt.Sprintf("run werft prepare %s", s.BuildVM)
}

// script is the seal command. On a systemd 255 guest it first removes the run
// key, which reached the disk through tmpfiles.
func (s *Seal) script(e Env) string {
	if s.tcp {
		return guest.ScriptCommand(assets.SealTCP+assets.Seal, e.User, e.WerftKey, e.Key)
	}
	return guest.ScriptCommand(assets.Seal, e.User, e.WerftKey)
}

// rootAddr is where the seal logs in: the vsock CID, or on a systemd 255
// guest the IPv4 DHCP lease of its new MAC. Known limit: it keeps the first
// DHCP lease of a guest that takes a second one during boot.
func (s *Seal) rootAddr(e Env, r *pipeline.Run, name string) (guest.Addr, error) {
	if !s.tcp {
		host, err := virt.VsockAddress(e.H, name)
		return guest.Addr{User: "root", Host: host}, err
	}
	e.printf("Waiting up to %v for a DHCP lease of %s", bootTimeout, name)
	var ip string
	err := r.Poll(bootTimeout, 2*time.Second, "no DHCP lease for "+name, func() bool {
		if _, ips := virt.DomainAddresses(e.H, name); len(ips) > 0 {
			ip = ips[0]
		}
		return ip != ""
	})
	if failure.Is(err, failure.Timeout) {
		return guest.Addr{}, failure.Wrap(failure.Timeout, err, "the guest of %s at '%s' must have its own DHCP configuration for a new MAC; seal cannot give it one on this boot", s.BuildVM, s.Label)
	}
	if err != nil {
		return guest.Addr{}, err
	}
	return guest.Addr{User: "root", Host: ip}, nil
}

// systemdFact reads the systemd version the seal script prints.
func systemdFact(out string) (int, error) {
	systemd, err := strconv.Atoi(strings.TrimSpace(out))
	if err != nil {
		return 0, failure.New(failure.Failed, "the seal script printed %q, not the systemd version", out)
	}
	return systemd, nil
}
