package steps

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// The prepare probe passes a guest without custom.conf, such as Ubuntu
// Server, and the stock file, and fails only where automatic login is on.
func TestAutologinOffProbe(t *testing.T) {
	if n := strings.Count(autologinOffProbe, gdmConf); n != 2 {
		t.Fatalf("the probe names %s %d times, want 2: the test would read the host's file", gdmConf, n)
	}
	for name, tt := range map[string]struct {
		conf string
		off  bool
	}{
		"no file":    {"", true},
		"stock file": {"[daemon]\n# AutomaticLoginEnable = true\n", true},
		"login on":   {"[daemon]\nAutomaticLoginEnable=true\n", false},
		"login on 1": {"[daemon]\n AutomaticLoginEnable = 1\n", false},
	} {
		path := filepath.Join(t.TempDir(), "custom.conf")
		if tt.conf != "" {
			if err := os.WriteFile(path, []byte(tt.conf), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		err := exec.Command("sh", "-c", strings.ReplaceAll(autologinOffProbe, gdmConf, path)).Run()
		if (err == nil) != tt.off {
			t.Errorf("%s: probe = %v, want off %v", name, err, tt.off)
		}
	}
}
