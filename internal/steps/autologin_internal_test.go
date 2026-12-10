package steps

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// The prepare probe passes the stock custom.conf with GDM as the display
// manager, and a guest without GDM or any other display manager, such as
// Ubuntu Server. It fails where GDM logs the user in by itself, where it
// cannot read the file, and where another display manager is enabled.
func TestAutologinOffProbe(t *testing.T) {
	const absent, stock = "", "[daemon]\n# AutomaticLoginEnable = true\n"
	for name, tt := range map[string]struct {
		conf     string
		mode     os.FileMode
		dmTarget string
		off      bool
	}{
		"no GDM, no display manager": {absent, 0, absent, true},
		"no GDM, other manager":      {absent, 0, "sddm.service", false},
		"stock file, GDM enabled":    {stock, 0o644, "gdm3.service", true},
		"stock file, none enabled":   {stock, 0o644, absent, true},
		"stock file, other manager":  {stock, 0o644, "lightdm.service", false},
		"automatic login":            {"[daemon]\nAutomaticLoginEnable=true\n", 0o644, "gdm3.service", false},
		"automatic login as 1":       {"[daemon]\n AutomaticLoginEnable = 1\n", 0o644, "gdm.service", false},
		"timed login":                {"[daemon]\nTimedLoginEnable=true\n", 0o644, "gdm3.service", false},
		"unreadable file":            {stock, 0, "gdm3.service", false},
	} {
		if tt.mode == 0 && tt.conf != absent && os.Geteuid() == 0 {
			t.Logf("%s: skipped, root reads every file", name)
			continue
		}
		dir := t.TempDir()
		conf, dm := filepath.Join(dir, "custom.conf"), filepath.Join(dir, "display-manager.service")
		if tt.conf != absent {
			if err := os.WriteFile(conf, []byte(tt.conf), tt.mode); err != nil {
				t.Fatal(err)
			}
		}
		if tt.dmTarget != absent {
			target := filepath.Join(dir, tt.dmTarget)
			if err := os.WriteFile(target, nil, 0o644); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(target, dm); err != nil {
				t.Fatal(err)
			}
		}
		probe := strings.NewReplacer(gdmConf, conf, displayManager, dm).Replace(autologinOffProbe)
		if strings.Contains(probe, "/etc/") {
			t.Fatalf("the probe still names a path of the host: %s", probe)
		}
		err := exec.Command("sh", "-c", probe).Run()
		if (err == nil) != tt.off {
			t.Errorf("%s: probe = %v, want off %v", name, err, tt.off)
		}
	}
}
