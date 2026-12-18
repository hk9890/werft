package drive

import (
	"bytes"
	"image"
	"image/draw"
	"image/png"
	"os"
	"path/filepath"
	"time"

	"github.com/hk9890/werft/internal/console"
	"github.com/hk9890/werft/internal/failure"
	"github.com/hk9890/werft/internal/virt"
)

// wakePause is how long a display gets to come back after the wake key.
const wakePause = 2 * time.Second

// Screen is a saved screenshot. Width and Height are those of the whole
// screen, also when the file holds a region of it: the pointer takes the
// pixels of the whole screen.
type Screen struct {
	Path   string `json:"path"`
	Width  int    `json:"width"`
	Height int    `json:"height"`
	// Dark is set when the screen shows no picture, also after the wake key.
	Dark bool `json:"dark"`
}

// Screenshot saves the screen of domain, or the region of it that is not
// empty, as a PNG file in dir named after now. It wakes a dark display first.
func Screenshot(h virt.Hypervisor, domain, dir string, region image.Rectangle, now time.Time, sleep func(time.Duration)) (Screen, error) {
	data, img, err := capture(h, domain)
	if err != nil {
		return Screen{}, err
	}
	dark := console.DarkImage(img)
	if dark && console.Wake(h, domain) == nil {
		sleep(wakePause)
		if data, img, err = capture(h, domain); err != nil {
			return Screen{}, err
		}
		dark = console.DarkImage(img)
	}
	size := img.Bounds()
	if !region.Empty() {
		if !region.In(size) {
			return Screen{}, failure.New(failure.Usage, "the region %dx%d+%d+%d is not inside the screen of %dx%d", region.Dx(), region.Dy(), region.Min.X, region.Min.Y, size.Dx(), size.Dy())
		}
		part := image.NewRGBA(image.Rect(0, 0, region.Dx(), region.Dy()))
		draw.Draw(part, part.Bounds(), img, region.Min, draw.Src)
		img, data = part, nil
	}
	// A whole screen that came as PNG is saved as it came: encoding a large
	// one takes a second.
	if !bytes.HasPrefix(data, []byte(pngMagic)) {
		var buf bytes.Buffer
		if err := png.Encode(&buf, img); err != nil {
			return Screen{}, failure.Wrap(failure.Failed, err, "encode the screenshot of %s", domain)
		}
		data = buf.Bytes()
	}
	path := filepath.Join(dir, "screen-"+now.UTC().Format("20060102-150405.000")+".png")
	if err := os.WriteFile(path, data, 0o600); err != nil {
		return Screen{}, failure.Wrap(failure.Failed, err, "save the screenshot of %s", domain)
	}
	return Screen{Path: path, Width: size.Dx(), Height: size.Dy(), Dark: dark}, nil
}

const pngMagic = "\x89PNG"

func capture(h virt.Hypervisor, domain string) ([]byte, image.Image, error) {
	var buf bytes.Buffer
	if _, err := h.Screenshot(domain, &buf); err != nil {
		return nil, nil, err
	}
	img, err := console.Decode(buf.Bytes())
	if err != nil {
		return nil, nil, failure.Wrap(failure.Failed, err, "decode the screenshot of %s", domain)
	}
	return buf.Bytes(), img, nil
}

// screenSize is the width and height of the screen of domain. libvirt tells
// them only with a screenshot; a PNG has them in its header.
func screenSize(h virt.Hypervisor, domain string) (width, height int, err error) {
	var buf bytes.Buffer
	if _, err := h.Screenshot(domain, &buf); err != nil {
		return 0, 0, err
	}
	if bytes.HasPrefix(buf.Bytes(), []byte(pngMagic)) {
		c, err := png.DecodeConfig(&buf)
		return c.Width, c.Height, failure.Wrap(failure.Failed, err, "decode the screenshot of %s", domain)
	}
	img, err := console.Decode(buf.Bytes())
	if err != nil {
		return 0, 0, failure.Wrap(failure.Failed, err, "decode the screenshot of %s", domain)
	}
	return img.Bounds().Dx(), img.Bounds().Dy(), nil
}
