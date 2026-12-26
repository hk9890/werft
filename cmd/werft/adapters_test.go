package main

import (
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/hk9890/werft/internal/state"
	"github.com/hk9890/werft/internal/virt"
)

func TestBuildVMRunTakesTheUserKeyFromConfig(t *testing.T) {
	for _, tt := range []struct {
		name, config, wantKey string
	}{
		{"default", "", "/home/u/.ssh/id_ed25519"},
		{"none", `user_key = ""`, ""},
	} {
		t.Run(tt.name, func(t *testing.T) {
			rh := newRPHost(t)
			t.Setenv("HOME", "/home/u")
			dir := filepath.Join(os.Getenv("XDG_CONFIG_HOME"), "werft")
			if err := os.MkdirAll(dir, 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(dir, "config.toml"), []byte(tt.config), 0o600); err != nil {
				t.Fatal(err)
			}
			c := &cli{dial: func() (virt.Hypervisor, error) { return rh.fake, nil }, shell: openSSH, host: hostSystem}
			r, closeRun, err := c.newBuildVMRun("vm", true, io.Discard, nil, false)
			if err != nil {
				t.Fatal(err)
			}
			defer closeRun()
			if r.UserKey != tt.wantKey {
				t.Errorf("UserKey = %q, want %q", r.UserKey, tt.wantKey)
			}
			root, err := state.Root()
			if err != nil {
				t.Fatal(err)
			}
			sshConfig, err := os.ReadFile(root.SSHConfig())
			if err != nil {
				t.Fatal(err)
			}
			hasUserKey := strings.Contains(string(sshConfig), `IdentityFile "/home/u/.ssh/id_ed25519"`)
			if hasUserKey != (tt.wantKey != "") {
				t.Errorf("ssh_config:\n%s", sshConfig)
			}
		})
	}
}
