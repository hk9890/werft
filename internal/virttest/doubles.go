package virttest

import (
	"encoding/base64"
	"image"
	"image/color"
	"image/png"
	"io"
	"strings"
	"testing"

	"github.com/hk9890/werft/internal/domxml"
	"github.com/hk9890/werft/internal/failure"
	"github.com/hk9890/werft/internal/secret"
)

// PromptScreen is a Fake whose every console shows a still picture, as the
// disk password prompt does.
type PromptScreen struct {
	*Fake
	// Shots counts the screenshots.
	Shots int
}

func (s *PromptScreen) Screenshot(domain string, w io.Writer) (string, error) {
	if _, err := s.Fake.Screenshot(domain, io.Discard); err != nil {
		return "", err
	}
	s.Shots++
	img := image.NewRGBA(image.Rect(0, 0, 4, 4))
	img.Set(1, 1, color.White)
	return "image/png", png.Encode(w, img)
}

// Secrets is a secret.Store that holds pass entries under their name, and
// keyring items under their attributes as secret.Attributes writes them.
type Secrets map[string]string

func (s Secrets) Lookup(attributes map[string]string) (string, error) {
	return s.Show(secret.Attributes(attributes))
}

func (s Secrets) Show(entry string) (string, error) {
	if v, ok := s[entry]; ok {
		return v, nil
	}
	return "", failure.New(failure.SecretUnavailable, "pass show %s failed", entry)
}

// NoTerminal is stdin that is no terminal, as for an agent.
type NoTerminal struct{}

func (NoTerminal) ReadSecret(prompt string) (string, error) {
	return "", failure.New(failure.SecretUnavailable, "%s: stdin is no terminal to ask on", prompt)
}

// CredentialsOf decodes the SMBIOS credentials of the domain definition text;
// empty when it has none.
func CredentialsOf(t *testing.T, text string) map[string]string {
	t.Helper()
	d, err := domxml.Parse(text)
	if err != nil {
		t.Fatal(err)
	}
	creds := map[string]string{}
	if len(d.SysInfo) == 0 {
		return creds
	}
	for _, entry := range d.SysInfo[0].SMBIOS.OEMStrings.Entry {
		name, value, _ := strings.Cut(strings.TrimPrefix(entry, "io.systemd.credential.binary:"), "=")
		data, err := base64.StdEncoding.DecodeString(value)
		if err != nil {
			t.Fatal(err)
		}
		creds[name] = string(data)
	}
	return creds
}
