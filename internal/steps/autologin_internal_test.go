package steps

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// The prepare probe passes the stock custom.conf and a guest without GDM or
// any other display manager, such as Ubuntu Server. It fails where GDM logs
// the user in by itself, where it cannot read the file, and where another
// display manager runs.
func TestAutologinOffProbe(t *testing.T) {
	const absent = ""
	for name, tt := range map[string]struct {
		conf     string
		mode     os.FileMode
		dmExists bool
		off      bool
	}{
		"no GDM, no display manager": {absent, 0, false, true},
		"no GDM, other manager":      {absent, 0, true, false},
		"stock file":                 {"[daemon]\n# AutomaticLoginEnable = true\n", 0o644, true, true},
		"automatic login":            {"[daemon]\nAutomaticLoginEnable=true\n", 0o644, true, false},
		"automatic login as 1":       {"[daemon]\n AutomaticLoginEnable = 1\n", 0o644, true, false},
		"timed login":                {"[daemon]\nTimedLoginEnable=true\n", 0o644, true, false},
		"unreadable file":            {"[daemon]\nAutomaticLoginEnable=true\n", 0, true, false},
	} {
		if tt.mode == 0 && tt.conf != absent && os.Geteuid() == 0 {
			continue
		}
		dir := t.TempDir()
		conf, dm := filepath.Join(dir, "custom.conf"), filepath.Join(dir, "display-manager.service")
		if tt.conf != absent {
			if err := os.WriteFile(conf, []byte(tt.conf), tt.mode); err != nil {
				t.Fatal(err)
			}
		}
		if tt.dmExists {
			if err := os.WriteFile(dm, nil, 0o644); err != nil {
				t.Fatal(err)
			}
		}
		probe := strings.NewReplacer(gdmConf, conf, displayManager, dm).Replace(autologinOffProbe)
		err := exec.Command("sh", "-c", probe).Run()
		if (err == nil) != tt.off {
			t.Errorf("%s: probe = %v, want off %v", name, err, tt.off)
		}
	}
}
