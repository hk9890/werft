// Package assets holds the generic guest helpers werft copies into a guest.
package assets

import (
	_ "embed"

	"github.com/hk9890/werft/internal/guest"
)

var (
	//go:embed unlock-keyring.js
	UnlockKeyring []byte
	//go:embed pinentry-auto
	PinentryAuto []byte
	// Hostname is a root script that names the guest $1.
	//go:embed hostname.sh
	Hostname string
	// Generalize is a root script that gives a clone named $1 its own
	// identity.
	//go:embed generalize.sh
	Generalize string
	// Seal is a root script that turns the copy of a build VM into a stock
	// image for user $1, without the werft key $2.
	//go:embed seal.sh
	Seal string
	// SealTCP runs before Seal on a systemd 255 guest. It takes the arguments
	// of Seal, and the public key of the seal run as $3.
	//go:embed seal-tcp.sh
	SealTCP string
	// Keymap is a gjs script that prints the keys that type each character
	// of its argument in the running desktop session.
	//go:embed keymap.js
	Keymap string
)

// Helpers are the files the upload step puts into the guest directory.
func Helpers() []guest.File {
	return []guest.File{
		{Name: "unlock-keyring.js", Data: UnlockKeyring, Mode: 0o755},
		{Name: "pinentry-auto", Data: PinentryAuto, Mode: 0o755},
	}
}
