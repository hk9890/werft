// Package drive sees and controls the screen of a lease from the host, through
// libvirt: screenshots, keys and the pointer. It needs no helper installed in
// the guest, and the guest cannot tell it from a person at the machine. Only
// typing asks the guest something: which keys type a character.
package drive

import "time"

// Settle is the wait after the last input event, so a screenshot that follows
// shows what the input did.
const Settle = 300 * time.Millisecond
