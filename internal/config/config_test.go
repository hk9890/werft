package config_test

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/hk9890/werft/internal/config"
	"github.com/hk9890/werft/internal/failure"
)

func write(t *testing.T, content string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "config.toml")
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestLoad(t *testing.T) {
	t.Setenv("HOME", "/home/u")
	defaults := config.Default()
	defaults.UserKey = "/home/u/.ssh/id_ed25519"
	tests := []struct {
		name    string
		path    string
		want    config.Config
		wantErr string
	}{
		{"missing file", filepath.Join(t.TempDir(), "none.toml"), defaults, ""},
		{"empty file", write(t, ""), defaults, ""},
		{"pool set", write(t, `pool = "lab"`), config.Config{Pool: "lab", UserKey: defaults.UserKey, Families: defaults.Families}, ""},
		{"VM memory limit set", write(t, "max_vm_memory_mib = 24576\n"), config.Config{Pool: "werft", MaxVMMemoryMiB: 24576, UserKey: defaults.UserKey, Families: defaults.Families}, ""},
		{"user key set", write(t, `user_key = "~/.ssh/id_ecdsa"`), config.Config{Pool: "werft", UserKey: "/home/u/.ssh/id_ecdsa", Families: defaults.Families}, ""},
		{"no user key", write(t, `user_key = ""`), config.Config{Pool: "werft", Families: defaults.Families}, ""},
		{"unknown key", write(t, "pool = \"lab\"\nlimit = 3\n"), config.Config{}, "unknown keys: limit"},
		{"program for memory pressure", write(t, "on_memory_pressure = \"~/bin/ask\"\n"), config.Config{Pool: "werft", OnMemoryPressure: "/home/u/bin/ask", UserKey: defaults.UserKey, Families: defaults.Families}, ""},
		{"VM memory limit of 0", write(t, "max_vm_memory_mib = 0\n"), config.Config{}, "max_vm_memory_mib is not a size"},
		{"negative VM memory limit", write(t, "max_vm_memory_mib = -1\n"), config.Config{}, "max_vm_memory_mib is not a size"},
		{"VM memory limit that overflows in bytes", write(t, "max_vm_memory_mib = 17592186044416\n"), config.Config{}, "max_vm_memory_mib is not a size"},
		{"empty pool", write(t, `pool = ""`), config.Config{}, "pool is empty"},
		{"syntax error", write(t, `pool = `), config.Config{}, "read "},
		{"family without detect", write(t, "[families.debian]\nsession = \"gnome-shell\"\n"), config.Config{}, "families.debian: detect is empty"},
		{"family with another autologin", write(t, "[families.debian]\ndetect = \"true\"\nautologin = \"sddm\"\n"), config.Config{}, `families.debian: autologin is "sddm"`},
		{"family without a name", write(t, "[families.\"\"]\ndetect = \"true\"\n"), config.Config{}, "a family has an empty name"},
		{"user key with a double quote", write(t, "user_key = '~/a\"b'\n"), config.Config{}, "has a double quote"},
		{"unknown family key", write(t, "[families.debian]\ndetect = \"true\"\ndesktop = \"gnome\"\n"), config.Config{}, "unknown keys: families.debian.desktop"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := config.Load(tt.path)
			if tt.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
					t.Fatalf("Load error = %v, want %q", err, tt.wantErr)
				}
				return
			}
			if err != nil || !reflect.DeepEqual(got, tt.want) {
				t.Errorf("Load = %+v, %v", got, err)
			}
		})
	}
}

func TestRecipeFor(t *testing.T) {
	t.Setenv("HOME", "/home/u")
	path := write(t, "recipe = \"~/setup/recipe.toml\"\n[recipes]\nomarchy-4-0 = \"omarchy.toml\"\nubuntu-24-04 = \"/abs.toml\"\n")
	c, err := config.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	for vm, want := range map[string]string{
		"ubuntu-26-04": "/home/u/setup/recipe.toml",
		"omarchy-4-0":  filepath.Join(filepath.Dir(path), "omarchy.toml"),
		"ubuntu-24-04": "/abs.toml",
	} {
		if got := c.RecipeFor(vm); got != want {
			t.Errorf("RecipeFor(%s) = %q, want %q", vm, got, want)
		}
	}
	if got := config.Default().RecipeFor("x"); got != "" {
		t.Errorf("default RecipeFor = %q", got)
	}
}

// A [families] table adds a family or replaces a built-in one as a whole;
// the other built-in families stay.
func TestFamilies(t *testing.T) {
	c, err := config.Load(write(t, "[families.omarchy]\ndetect = \"[ -d /usr/share/omarchy ]\"\nsession = \"Hyprland\"\n"))
	if err != nil {
		t.Fatal(err)
	}
	want := config.Default().Families
	want["omarchy"] = config.Family{Detect: "[ -d /usr/share/omarchy ]", Session: "Hyprland"}
	if !reflect.DeepEqual(c.Families, want) {
		t.Errorf("Families = %+v, want %+v", c.Families, want)
	}
	if got := c.Families.Names(); !reflect.DeepEqual(got, []string{"omarchy", "ubuntu"}) {
		t.Errorf("Names = %q", got)
	}
	if c, err = config.Load(write(t, "[families.ubuntu]\ndetect = \"true\"\nkeep_awake = \"xset s off\"\n")); err != nil {
		t.Fatal(err)
	}
	if got := c.Families["ubuntu"]; got != (config.Family{Detect: "true", KeepAwake: "xset s off"}) {
		t.Errorf("replaced ubuntu = %+v", got)
	}
	if got := config.Default().Families["ubuntu"]; got.Detect == "true" {
		t.Error("a config table changed the built-in family of every caller")
	}
}

func TestDetect(t *testing.T) {
	families := config.Default().Families
	families["omarchy"] = config.Family{Detect: "[ -d /usr/share/omarchy ]"}
	matches := func(probes ...string) func(string) (bool, error) {
		return func(cmd string) (bool, error) { return slices.Contains(probes, cmd), nil }
	}
	loginFails := func(string) (bool, error) { return false, errors.New("ssh: connection timed out") }
	ubuntu, omarchy := families["ubuntu"].Detect, families["omarchy"].Detect
	for _, tt := range []struct {
		name    string
		probe   func(string) (bool, error)
		want    string
		wantErr bool
	}{
		{"ubuntu", matches(ubuntu), "ubuntu", false},
		{"omarchy", matches(omarchy), "omarchy", false},
		{"no match", matches(), "", false},
		{"two matches", matches(ubuntu, omarchy), "", true},
		{"login fails", loginFails, "", true},
	} {
		got, err := families.Detect(tt.probe)
		if got != tt.want || (err != nil) != tt.wantErr {
			t.Errorf("%s: Detect = %q, %v", tt.name, got, err)
		}
		if tt.name == "two matches" && (!failure.Is(err, failure.Usage) || !strings.Contains(err.Error(), "omarchy and ubuntu")) {
			t.Errorf("%s: err = %v, want a usage error that names both", tt.name, err)
		}
	}
}

// The built-in ubuntu probe matches the os-release of Ubuntu only.
func TestUbuntuProbe(t *testing.T) {
	dir := t.TempDir()
	probe := config.Default().Families["ubuntu"].Detect
	for osRelease, want := range map[string]bool{
		"NAME=\"Ubuntu\"\nID=ubuntu\nID_LIKE=debian\n":                   true,
		"NAME=\"Debian GNU/Linux\"\nID=debian\n":                         false,
		"NAME=\"Linux Mint\"\nID=linuxmint\nID_LIKE=\"ubuntu debian\"\n": false,
	} {
		path := filepath.Join(dir, "os-release")
		if err := os.WriteFile(path, []byte(osRelease), 0o600); err != nil {
			t.Fatal(err)
		}
		err := exec.Command("sh", "-c", strings.ReplaceAll(probe, "/etc/os-release", path)).Run()
		if (err == nil) != want {
			t.Errorf("probe on %q: %v, want match %v", osRelease, err, want)
		}
	}
}

func TestPath(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", "/xdg")
	if p, _ := config.Path(); p != "/xdg/werft/config.toml" {
		t.Errorf("Path = %q", p)
	}
	t.Setenv("XDG_CONFIG_HOME", "")
	t.Setenv("HOME", "/home/u")
	if p, _ := config.Path(); p != "/home/u/.config/werft/config.toml" {
		t.Errorf("Path = %q", p)
	}
}
