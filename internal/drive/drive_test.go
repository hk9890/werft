package drive_test

import (
	"bytes"
	"context"
	"errors"
	"image"
	"image/color"
	"image/png"
	"io"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/hk9890/werft/internal/drive"
	"github.com/hk9890/werft/internal/failure"
	"github.com/hk9890/werft/internal/guest"
	"github.com/hk9890/werft/internal/virt"
	"github.com/hk9890/werft/internal/virttest"
)

const tablet = "<input type='tablet' bus='usb'/>"

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

// running is a running domain vm with the given devices and a screen.
func running(t *testing.T, devices string, screen []byte) *virttest.Fake {
	t.Helper()
	return runningWith(t, "<features><vmport state='off'/></features>", devices, screen)
}

// runningWith is running with the features of the domain.
func runningWith(t *testing.T, features, devices string, screen []byte) *virttest.Fake {
	t.Helper()
	f := virttest.New()
	_, err := f.DefineDomain("<domain type='kvm'><name>vm</name>" + features + "<devices>" + devices + "</devices></domain>")
	must(t, err)
	must(t, f.StartDomain("vm"))
	f.SetScreenshot("vm", "image/png", screen)
	return f
}

// picture is a PNG of w x h pixels with one lit pixel at x, y; none when the
// pixel is outside.
func picture(t *testing.T, w, h, x, y int) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for i := 3; i < len(img.Pix); i += 4 {
		img.Pix[i] = 0xff
	}
	img.Set(x, y, color.White)
	var buf bytes.Buffer
	must(t, png.Encode(&buf, img))
	return buf.Bytes()
}

func noSleep(time.Duration) {}

// noWarning fails t on a warning.
func noWarning(t *testing.T) func(string) {
	return func(note string) { t.Errorf("unexpected warning: %s", note) }
}

var now = time.Date(2026, 11, 3, 10, 0, 0, 0, time.UTC)

func TestScreenshot(t *testing.T) {
	screen := picture(t, 200, 100, 150, 60)
	f := running(t, "", screen)
	s, err := drive.Screenshot(f, "vm", t.TempDir(), image.Rectangle{}, now, noSleep)
	must(t, err)
	saved, err := os.ReadFile(s.Path)
	must(t, err)
	if s.Width != 200 || s.Height != 100 || s.Dark || !strings.HasSuffix(s.Path, "/screen-20261103-100000.000.png") || !bytes.Equal(saved, screen) {
		t.Errorf("screen = %+v with %d bytes, want the %d bytes of the screenshot", s, len(saved), len(screen))
	}
	if keys := f.SentKeys("vm"); len(keys) != 0 {
		t.Errorf("a lit screen got the keys %v", keys)
	}
}

// TestScreenshotRegion: the file holds the region alone, and the size stays
// that of the screen.
func TestScreenshotRegion(t *testing.T) {
	f := running(t, "", picture(t, 200, 100, 150, 60))
	s, err := drive.Screenshot(f, "vm", t.TempDir(), image.Rect(140, 50, 170, 70), now, noSleep)
	must(t, err)
	file, err := os.Open(s.Path)
	must(t, err)
	defer func() { _ = file.Close() }()
	img, err := png.Decode(file)
	must(t, err)
	if r, _, _, _ := img.At(10, 10).RGBA(); img.Bounds() != image.Rect(0, 0, 30, 20) || r != 0xffff || s.Width != 200 || s.Height != 100 {
		t.Errorf("region = %v with pixel %x, screen %+v", img.Bounds(), r, s)
	}
	dir := t.TempDir()
	if _, err := drive.Screenshot(f, "vm", dir, image.Rect(140, 50, 201, 70), now, noSleep); !failure.Is(err, failure.Usage) || !strings.Contains(err.Error(), "200x100") {
		t.Errorf("a region outside the screen = %v, want usage with the size", err)
	}
	if files, _ := os.ReadDir(dir); len(files) != 0 {
		t.Errorf("a refused region left %v", files)
	}
}

// TestScreenshotWakesADarkScreen: a dark screen gets the wake key and a
// second look; one that stays dark is saved and says so.
func TestScreenshotWakesADarkScreen(t *testing.T) {
	dark, lit := picture(t, 20, 10, -1, -1), picture(t, 20, 10, 3, 3)
	for _, wakes := range []bool{true, false} {
		f := running(t, "", dark)
		s, err := drive.Screenshot(f, "vm", t.TempDir(), image.Rectangle{}, now, func(time.Duration) {
			if wakes {
				f.SetScreenshot("vm", "image/png", lit)
			}
		})
		must(t, err)
		if s.Dark == wakes || len(f.SentKeys("vm")) != 1 {
			t.Errorf("wakes %v: screen = %+v, keys %v", wakes, s, f.SentKeys("vm"))
		}
	}
}

func TestClick(t *testing.T) {
	f := running(t, tablet, picture(t, 200, 100, 1, 1))
	must(t, drive.Click(f, "vm", 100, 0, virt.ButtonRight, 2, noSleep, noWarning(t)))
	want := []string{"move 16465 163", "right true", "right false", "right true", "right false"}
	if got := f.PointerEvents("vm"); !slices.Equal(got, want) {
		t.Errorf("events = %q, want %q", got, want)
	}
}

// TestClickWarnsWithVMPort: a domain that leaves vmport on gets the click
// and a warning that it can land elsewhere.
func TestClickWarnsWithVMPort(t *testing.T) {
	f := runningWith(t, "", tablet, picture(t, 200, 100, 1, 1))
	var notes []string
	must(t, drive.Click(f, "vm", 5, 5, virt.ButtonLeft, 1, noSleep, func(note string) { notes = append(notes, note) }))
	if len(notes) != 1 || !strings.Contains(notes[0], "vmport state='off'") || len(f.PointerEvents("vm")) != 3 {
		t.Errorf("warnings %q with events %q, want one warning and the click", notes, f.PointerEvents("vm"))
	}
}

func TestClickRefuses(t *testing.T) {
	f := running(t, tablet, picture(t, 200, 100, 1, 1))
	for _, p := range [][2]int{{200, 5}, {5, 100}, {-1, 5}, {5, -1}} {
		if err := drive.Click(f, "vm", p[0], p[1], virt.ButtonLeft, 1, noSleep, noWarning(t)); !failure.Is(err, failure.Usage) {
			t.Errorf("click at %v = %v, want usage", p, err)
		}
	}
	if got := f.PointerEvents("vm"); len(got) != 0 {
		t.Errorf("a refused click sent %q", got)
	}
	plain := running(t, "<input type='mouse' bus='ps2'/>", picture(t, 200, 100, 1, 1))
	if err := drive.Click(plain, "vm", 5, 5, virt.ButtonLeft, 1, noSleep, noWarning(t)); !failure.Is(err, failure.Unsupported) {
		t.Errorf("click without a tablet = %v, want unsupported", err)
	}
}

// austrian is what keymap.js prints for a GNOME session with the Austrian
// layout, whose second layout is the US one.
const austrian = `94 15,1,1 | 49,0,0
64 24,0,2 11,1,1 |
65 38,0,1 38,1,1 |
122 29,0,0 52,1,0 |
8364 443,0,0 26,0,3 26,0,2 |
233  |
`

// layoutShell is a guest that prints layout, or fails with err.
type layoutShell struct {
	layout string
	err    error
	cmds   []string
}

func (s *layoutShell) Run(_ context.Context, _ guest.Addr, cmd string, _ io.Reader, stdout, _ io.Writer) error {
	s.cmds = append(s.cmds, cmd)
	_, _ = io.WriteString(stdout, s.layout)
	return s.err
}

func keyboard(f *virttest.Fake, sh guest.Shell) drive.Keyboard {
	return drive.Keyboard{H: f, Domain: "vm", Shell: sh, Addr: guest.Addr{User: "tester", Host: "abc123"}, Sleep: noSleep}
}

func equal(a, b [][]uint32) bool { return slices.EqualFunc(a, b, slices.Equal[[]uint32]) }

// TestType: each character is the key of the first layout of the guest with
// the fewest modifiers, "^" is a dead key and Space, and the media key for €
// does not count.
func TestType(t *testing.T) {
	f := running(t, "", nil)
	must(t, keyboard(f, &layoutShell{layout: austrian}).Type(context.Background(), "z A@\n€^"))
	want := [][]uint32{{21}, {57}, {42, 30}, {100, 16}, {28}, {100, 18}, {41}, {57}}
	if got := f.SentKeys("vm"); !equal(got, want) {
		t.Errorf("keys = %v, want %v", got, want)
	}
}

// TestTypeSendsCodePoints: the characters reach gjs as code points, so a
// text such as "-cd" is no option of gjs.
func TestTypeSendsCodePoints(t *testing.T) {
	f := running(t, "", nil)
	sh := &layoutShell{layout: "45 20,0,0 |\n99 54,0,0 |\n100 40,0,0 |\n"}
	must(t, keyboard(f, sh).Type(context.Background(), "-cd"))
	if len(sh.cmds) != 1 || !strings.Contains(sh.cmds[0], " '45,99,100'") {
		t.Errorf("commands = %q, want the code points as the last argument", sh.cmds)
	}
}

// TestTypeWaitsForQEMU: QEMU plays a chord for twice 20 ms per key, and a
// shorter pause would fill its queue.
func TestTypeWaitsForQEMU(t *testing.T) {
	f := running(t, "", nil)
	var slept time.Duration
	k := keyboard(f, &layoutShell{layout: austrian})
	k.Sleep = func(d time.Duration) { slept += d }
	must(t, k.Press(context.Background(), []string{"z", "A", "ctrl+shift+z"}))
	if played := (1 + 2 + 3) * 40 * time.Millisecond; slept < played+drive.Settle {
		t.Errorf("slept %v, want at least the %v QEMU plays and %v", slept, played, drive.Settle)
	}
}

func TestPress(t *testing.T) {
	f := running(t, "", nil)
	must(t, keyboard(f, &layoutShell{layout: austrian + "43 35,0,0 |\n"}).Press(context.Background(), []string{"ctrl+shift+z", "shift+A", "ctrl++", "+", "enter"}))
	want := [][]uint32{{29, 42, 21}, {42, 30}, {29, 27}, {27}, {28}}
	if got := f.SentKeys("vm"); !equal(got, want) {
		t.Errorf("keys = %v, want %v", got, want)
	}
}

// TestNamedKeysAskNoLayout: named keys work where no desktop session runs.
func TestNamedKeysAskNoLayout(t *testing.T) {
	f, sh := running(t, "", nil), &layoutShell{err: errors.New("no login")}
	must(t, keyboard(f, sh).Press(context.Background(), []string{"alt+f4", "esc"}))
	if got := f.SentKeys("vm"); !equal(got, [][]uint32{{56, 62}, {1}}) || len(sh.cmds) != 0 {
		t.Errorf("keys = %v after the guest commands %q", got, sh.cmds)
	}
}

// TestKeyboardSendsNothingOnError: a text or a combination that cannot be
// sent whole is not sent in part.
func TestKeyboardSendsNothingOnError(t *testing.T) {
	at := &layoutShell{layout: austrian}
	for name, tt := range map[string]struct {
		sh   *layoutShell
		use  func(drive.Keyboard) error
		kind failure.Kind
		want string
	}{
		"character without a key": {at, func(k drive.Keyboard) error { return k.Type(context.Background(), "zé") }, failure.Usage, "types 'é'"},
		"unknown key name":        {at, func(k drive.Keyboard) error { return k.Press(context.Background(), []string{"enter", "ctrl+foo"}) }, failure.Usage, `no key "foo"`},
		"empty part":              {at, func(k drive.Keyboard) error { return k.Press(context.Background(), []string{""}) }, failure.Usage, `no key ""`},
		"dead key in a chord":     {at, func(k drive.Keyboard) error { return k.Press(context.Background(), []string{"enter", "ctrl+^"}) }, failure.Usage, "two key presses"},
		"no desktop session":      {&layoutShell{err: &guest.ExitError{Code: guest.NoSession}}, func(k drive.Keyboard) error { return k.Type(context.Background(), "z") }, failure.Unsupported, "--desktop"},
		"no gjs":                  {&layoutShell{err: &guest.ExitError{Code: 127}}, func(k drive.Keyboard) error { return k.Type(context.Background(), "z") }, failure.Unsupported, "install gjs"},
		"failed login":            {&layoutShell{err: errors.New("no login")}, func(k drive.Keyboard) error { return k.Type(context.Background(), "z") }, failure.Failed, "no login"},
		"broken output":           {&layoutShell{layout: "what\n"}, func(k drive.Keyboard) error { return k.Type(context.Background(), "z") }, failure.Failed, "unexpected line"},
	} {
		f := running(t, "", nil)
		if err := tt.use(keyboard(f, tt.sh)); !failure.Is(err, tt.kind) || !strings.Contains(err.Error(), tt.want) {
			t.Errorf("%s = %v, want %s with %q", name, err, tt.kind, tt.want)
		}
		if got := f.SentKeys("vm"); len(got) != 0 {
			t.Errorf("%s sent the keys %v", name, got)
		}
	}
}
