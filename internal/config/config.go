// Package config loads ~/.config/werft/config.toml. The file is optional; a
// key it does not set keeps its default.
package config

import (
	"errors"
	"fmt"
	"maps"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/BurntSushi/toml"

	"github.com/hk9890/werft/internal/failure"
)

type Config struct {
	// Pool is the libvirt storage pool for stock images and lease overlays.
	Pool string `toml:"pool"`
	// MaxVMMemoryMiB is the memory, in MiB, that all VMs of the host together
	// can have when werft lease adds one. 0 means that the file does not set
	// it; lease.Env.MaxVMMemory says what then holds.
	MaxVMMemoryMiB uint64 `toml:"max_vm_memory_mib"`
	// OnMemoryPressure is the program that werft lease starts when it refuses
	// a lease because of MaxVMMemoryMiB. Empty means none.
	OnMemoryPressure string `toml:"on_memory_pressure"`
	// Recipe is the provision recipe of every build VM that Recipes does not
	// name.
	Recipe string `toml:"recipe"`
	// Recipes maps a build VM to its provision recipe.
	Recipes map[string]string `toml:"recipes"`
	// UserKey is the user's own private key; prepare installs its public
	// half in build VMs. Empty means none.
	UserKey string `toml:"user_key"`
	// Families are the guest families that detect-guest and seal tell
	// apart: the built-in ubuntu and each [families.<name>] table.
	Families Families `toml:"families"`
}

// Family is a kind of guest that werft knows by a probe. It says how the
// guest logs its user in to the desktop, and which process shows that the
// desktop session is up.
type Family struct {
	// Detect is a shell test that werft runs in the guest; exit status 0
	// means the guest is of this family.
	Detect string `toml:"detect"`
	// Session is the process of the user's desktop session. Empty means the
	// family has no desktop that werft knows.
	Session string `toml:"session"`
	// Autologin is "gdm" when werft turns on automatic login in
	// /etc/gdm3/custom.conf, and empty when the guest logs its user in by
	// itself.
	Autologin string `toml:"autologin"`
	// KeepAwake is a shell command that stops the desktop session of a lease
	// from locking or blanking its screen when nobody uses it. Empty means
	// that werft changes nothing.
	KeepAwake string `toml:"keep_awake"`
}

// Families maps a family name to its family.
type Families map[string]Family

// builtinFamilies returns a new map on each call, because the TOML decoder
// writes the [families] tables of config.toml into it.
func builtinFamilies() Families {
	return Families{"ubuntu": {
		Detect: "grep -qx 'ID=ubuntu' /etc/os-release", Session: "gnome-shell", Autologin: "gdm",
		KeepAwake: "gsettings set org.gnome.desktop.session idle-delay 0",
	}}
}

// Names are the family names, sorted.
func (f Families) Names() []string { return slices.Sorted(maps.Keys(f)) }

// Detect runs the detect probe of every family and gives the one family
// that matches, or "" when none does. Two matches are a usage error, so the
// result does not depend on the order of the probes. An error of probe, such
// as a failed login, stops the detection: it says nothing about the family.
func (f Families) Detect(probe func(cmd string) (bool, error)) (string, error) {
	var matched []string
	for _, name := range f.Names() {
		ok, err := probe(f[name].Detect)
		if err != nil {
			return "", err
		}
		if ok {
			matched = append(matched, name)
		}
	}
	switch len(matched) {
	case 0:
		return "", nil
	case 1:
		return matched[0], nil
	}
	return "", failure.New(failure.Usage, "the guest matches the families %s; make their detect probes in config.toml exclusive", strings.Join(matched, " and "))
}

// RecipeFor is the recipe path of build VM vm, empty when there is none.
func (c Config) RecipeFor(vm string) string {
	if path, ok := c.Recipes[vm]; ok {
		return path
	}
	return c.Recipe
}

// PoolPath is the directory werft gives the pool when it creates it.
func (c Config) PoolPath() string { return filepath.Join("/var/lib/libvirt/images", c.Pool) }

func Default() Config {
	return Config{Pool: "werft", UserKey: "~/.ssh/id_ed25519", Families: builtinFamilies()}
}

// Path is $XDG_CONFIG_HOME/werft/config.toml, else ~/.config/werft/config.toml.
func Path() (string, error) {
	if x := os.Getenv("XDG_CONFIG_HOME"); x != "" {
		return filepath.Join(x, "werft", "config.toml"), nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("resolve home directory: %w", err)
	}
	return filepath.Join(home, ".config", "werft", "config.toml"), nil
}

// Load reads the file at path over the defaults. A missing file gives the
// defaults; a key werft does not know is an error, so a typo does not pass
// silently.
func Load(path string) (Config, error) {
	c := Default()
	md, err := toml.DecodeFile(path, &c)
	if errors.Is(err, os.ErrNotExist) {
		return resolvePaths(filepath.Dir(path), Default()), nil
	}
	if err != nil {
		return Config{}, fmt.Errorf("read %s: %w", path, err)
	}
	if undecoded := md.Undecoded(); len(undecoded) > 0 {
		keys := make([]string, len(undecoded))
		for i, k := range undecoded {
			keys[i] = k.String()
		}
		return Config{}, fmt.Errorf("read %s: unknown keys: %s", path, strings.Join(keys, ", "))
	}
	if c.Pool == "" {
		return Config{}, fmt.Errorf("read %s: pool is empty", path)
	}
	// The decoder turns a negative number into a huge one, and the size in
	// bytes must fit too.
	if md.IsDefined("max_vm_memory_mib") && (c.MaxVMMemoryMiB == 0 || c.MaxVMMemoryMiB > math.MaxUint64>>20) {
		return Config{}, fmt.Errorf("read %s: max_vm_memory_mib is not a size in MiB of at least 1; set one or leave the key out", path)
	}
	for _, name := range c.Families.Names() {
		f := c.Families[name]
		if name == "" {
			return Config{}, fmt.Errorf("read %s: a family has an empty name", path)
		}
		if f.Detect == "" {
			return Config{}, fmt.Errorf("read %s: families.%s: detect is empty", path, name)
		}
		if f.Autologin != "" && f.Autologin != "gdm" {
			return Config{}, fmt.Errorf(`read %s: families.%s: autologin is %q; set "gdm" or leave it out`, path, name, f.Autologin)
		}
	}
	if strings.Contains(c.UserKey, `"`) {
		return Config{}, fmt.Errorf("read %s: user_key %q has a double quote, which an ssh_config cannot hold", path, c.UserKey)
	}
	return resolvePaths(filepath.Dir(path), c), nil
}

// resolvePaths resolves the path keys of c as resolve does.
func resolvePaths(dir string, c Config) Config {
	c.Recipe = resolve(dir, c.Recipe)
	for vm, p := range c.Recipes {
		c.Recipes[vm] = resolve(dir, p)
	}
	c.UserKey = resolve(dir, c.UserKey)
	c.OnMemoryPressure = resolve(dir, c.OnMemoryPressure)
	return c
}

// resolve expands a leading ~/ and makes a relative path relative to dir.
func resolve(dir, path string) string {
	if rest, ok := strings.CutPrefix(path, "~/"); ok {
		if home, err := os.UserHomeDir(); err == nil {
			return filepath.Join(home, rest)
		}
	}
	if path == "" || filepath.IsAbs(path) {
		return path
	}
	return filepath.Join(dir, path)
}
