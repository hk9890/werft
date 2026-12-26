package lease_test

import (
	"context"
	"errors"
	"io"
	"os"
	"testing"
	"time"

	"github.com/hk9890/werft/internal/config"
	"github.com/hk9890/werft/internal/guest"
	"github.com/hk9890/werft/internal/image"
	"github.com/hk9890/werft/internal/lease"
	"github.com/hk9890/werft/internal/state"
	"github.com/hk9890/werft/internal/virt"
	"github.com/hk9890/werft/internal/virttest"
)

// stockDomain is the definition seal keeps: the build VM on the stock
// volumes, with an installer ISO it leaves shared.
const stockDomain = `<domain type='kvm'><name>vm-plain-20261102</name><title>build VM</title><memory unit='MiB'>1024</memory><os firmware='efi'>
<type arch='x86_64' machine='q35'>hvm</type>
<loader readonly='yes' type='pflash'>/usr/share/OVMF/OVMF_CODE_4M.fd</loader>
<nvram format='qcow2'>/werft/vm-plain-20261102_VARS.qcow2</nvram></os><devices>
<disk type='file' device='disk'><driver name='qemu' type='qcow2'/><source file='/werft/vm-plain-20261102.qcow2'/><target dev='vda'/></disk>
<disk type='file' device='cdrom'><driver name='qemu' type='raw'/><source file='/iso'/><target dev='sda'/><readonly/></disk>
<interface type='network'><mac address='52:54:00:00:00:01'/><source network='default'/></interface>
<vsock model='virtio'><cid auto='yes'/></vsock>
</devices></domain>`

func record() image.Record {
	return image.Record{
		Name: "vm-plain-20261102", Image: "vm", Tier: "plain", Version: "20261102", Source: "vm", Label: "provision-base",
		Pool: "werft", Disk: "vm-plain-20261102.qcow2", NVRAM: "vm-plain-20261102_VARS.qcow2",
		User: "tester", Family: "ubuntu", Systemd: 259, Domain: stockDomain,
	}
}

func world(t *testing.T) *virttest.Fake {
	t.Helper()
	f := virttest.New()
	must(t, virt.EnsurePool(f, "werft", "/werft"))
	_, err := f.CreateVolume("werft", "<volume><name>vm-plain-20261102.qcow2</name><capacity unit='G'>20</capacity></volume>")
	must(t, err)
	_, err = f.CreateVolume("werft", "<volume><name>vm-plain-20261102_VARS.qcow2</name><capacity>0</capacity></volume>")
	must(t, err)
	return f
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

// shell answers a login when up says so, and logs the ssh_config and
// address of each.
type shell struct {
	up bool
	// said is what a failed login writes to stderr.
	said   string
	config string
	logins []string
}

func (s *shell) Run(_ context.Context, addr guest.Addr, _ string, _ io.Reader, _, stderr io.Writer) error {
	s.logins = append(s.logins, addr.String())
	if !s.up {
		_, _ = io.WriteString(stderr, s.said)
		return errors.New("connection refused")
	}
	return nil
}

// catalogTOML is the images.toml that holds record().
const catalogTOML = `[[image]]
name = "vm-plain-20261102"
image = "vm"
tier = "plain"
`

func env(t *testing.T, f *virttest.Fake, sh *shell) lease.Env {
	t.Helper()
	dir := state.Dir(t.TempDir())
	must(t, os.WriteFile(dir.Images(), []byte(catalogTOML), 0o600))
	return lease.Env{
		Ctx: context.Background(), H: f, Dir: dir, Prefix: "werft-", Families: config.Default().Families,
		Shell: func(sshConfig string) guest.Shell { sh.config = sshConfig; return sh },
		NewKey: func(path string) error {
			if err := os.WriteFile(path, []byte("private"), 0o600); err != nil {
				return err
			}
			return os.WriteFile(path+".pub", []byte("ssh-ed25519 AAAAlease werft\n"), 0o600)
		},
		Global: func() (func(), error) { return func() {}, nil },
		Now:    func() time.Time { return time.Date(2026, 11, 3, 10, 0, 0, 0, time.UTC) },
		Sleep:  func(time.Duration) {},
		Out:    io.Discard,
	}
}

func luksRecord() image.Record {
	rec := record()
	rec.LUKS, rec.DiskPasswordPass = true, "werft/guest-password"
	return rec
}
