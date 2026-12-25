package lease

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/hk9890/werft/internal/console"
)

// KeepEvidence is how many screens of failed boots the evidence directory
// keeps: the newest.
const KeepEvidence = 10

// WakePause is how long a display gets to come back after the wake key,
// before the screenshot.
const WakePause = 2 * time.Second

// evidence saves the last screen of a lease that did not boot by itself,
// before the release destroys it, or that did not come back from a reboot,
// and is the note the error gets: where the
// screen is, or why it is not there, and whether it shows no picture. A
// cancelled lease gets no screen, and neither does one whose domain never
// started; their errors have no note.
//
// When the SSH wait timed out, the error before the note can end with the
// last ssh try. "Permission denied (publickey)." there means that the guest
// answered and refused the lease key.
func evidence(e Env, domain string) string {
	path, dark, err := saveScreen(e, domain)
	switch {
	case err != nil:
		return fmt.Sprintf("; no last screen saved: %v", err)
	case dark:
		return "; its last screen is in " + path + ", and it shows no picture: the display of the VM was off or black"
	}
	return "; its last screen is in " + path
}

// saveScreen writes the screen of the running domain to the evidence
// directory as <YYYYmmdd-HHMMSS>-<domain><ext>, the time in UTC, then
// removes all but the KeepEvidence newest files there. The time comes
// first, so the names sort by age. The prune never removes the new file.
// dark is console.Dark of a screen of a known image type that decodes.
//
// The boot waits (the disk prompt, DHCP, SSH) can last longer than the idle
// delay after which a login screen turns its display off, 300 s in GNOME;
// QEMU then shows a placeholder. So saveScreen first presses the wake key.
// A failed key press leaves the screen as it is, and the screenshot still
// goes ahead.
func saveScreen(e Env, domain string) (path string, dark bool, err error) {
	if console.Wake(e.H, domain) == nil {
		e.Sleep(WakePause)
	}
	var buf bytes.Buffer
	mime, err := e.H.Screenshot(domain, &buf)
	if err != nil {
		return "", false, err
	}
	ext, known := screenExt[mime]
	if !known {
		ext = ".bin"
	}
	dir := e.Dir.Evidence()
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", false, err
	}
	path = filepath.Join(dir, e.Now().UTC().Format("20060102-150405")+"-"+domain+ext)
	if err := os.WriteFile(path, buf.Bytes(), 0o600); err != nil {
		return "", false, err
	}
	entries, _ := os.ReadDir(dir)
	older := slices.DeleteFunc(entries, func(f os.DirEntry) bool { return f.Name() == filepath.Base(path) })
	for _, old := range older[:max(0, len(older)-(KeepEvidence-1))] {
		_ = os.Remove(filepath.Join(dir, old.Name()))
	}
	dark, derr := console.Dark(buf.Bytes())
	return path, known && derr == nil && dark, nil
}

// screenExt is the file extension of each image type a screenshot gives.
// Any other type gets .bin, so no viewer takes it for an image.
var screenExt = map[string]string{
	"image/png":               ".png",
	"image/x-portable-pixmap": ".ppm",
}
