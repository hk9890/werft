package libvirt

import (
	"bytes"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"strings"
	"testing"
	"time"

	golibvirt "github.com/digitalocean/go-libvirt"
	"github.com/digitalocean/go-libvirt/socket"
	"github.com/digitalocean/go-libvirt/socket/dialers"

	"github.com/hk9890/werft/internal/failure"
)

const (
	remoteProgram        = 0x20008086
	qemuProgram          = 0x20008087
	procConnectOpen      = 1
	procConnectClose     = 2
	procDomainLookup     = 23
	procAuthList         = 66
	procDomainScreenshot = 211
)

var png = []byte("\x89PNG\r\n\x1a\nimage data")

// fakeDaemon answers the calls Screenshot makes. The screenshot stream sends
// png in one data packet, then ends as end does.
type fakeDaemon struct {
	conn net.Conn
	end  func(d *fakeDaemon, serial uint32)
	// monitor is the reply of QEMU to each monitor command.
	monitor string
}

func (d *fakeDaemon) send(proc, typ, serial, status uint32, payload []byte) {
	var b bytes.Buffer
	for _, v := range []uint32{uint32(28 + len(payload)), remoteProgram, 1, proc, typ, serial, status} {
		_ = binary.Write(&b, binary.BigEndian, v)
	}
	b.Write(payload)
	_, _ = d.conn.Write(b.Bytes())
}

func (d *fakeDaemon) serve() {
	for {
		head := make([]byte, 28)
		if _, err := io.ReadFull(d.conn, head); err != nil {
			return
		}
		body := make([]byte, binary.BigEndian.Uint32(head[0:4])-28)
		if _, err := io.ReadFull(d.conn, body); err != nil {
			return
		}
		if binary.BigEndian.Uint32(head[4:8]) == qemuProgram {
			d.send(binary.BigEndian.Uint32(head[12:16]), socket.Reply, binary.BigEndian.Uint32(head[20:24]), socket.StatusOK, xdrString(d.monitor))
			continue
		}
		proc, serial := binary.BigEndian.Uint32(head[12:16]), binary.BigEndian.Uint32(head[20:24])
		switch proc {
		case procAuthList:
			d.send(proc, socket.Reply, serial, socket.StatusOK, xdrUint32(0))
		case procConnectOpen, procConnectClose:
			d.send(proc, socket.Reply, serial, socket.StatusOK, nil)
		case procDomainLookup:
			payload := append(xdrString("vm1"), make([]byte, 16+4)...)
			d.send(proc, socket.Reply, serial, socket.StatusOK, payload)
		case procDomainScreenshot:
			d.send(proc, socket.Reply, serial, socket.StatusOK, append(xdrUint32(1), xdrString("image/png")...))
			d.send(proc, socket.Stream, serial, socket.StatusContinue, png)
			d.end(d, serial)
		}
	}
}

func xdrUint32(v uint32) []byte { return binary.BigEndian.AppendUint32(nil, v) }

func xdrString(s string) []byte {
	b := append(xdrUint32(uint32(len(s))), s...)
	return append(b, make([]byte, (4-len(s)%4)%4)...)
}

func endOfStream(d *fakeDaemon, serial uint32) {
	d.send(procDomainScreenshot, socket.Stream, serial, socket.StatusOK, nil)
}

func hangUp(d *fakeDaemon, _ uint32) { _ = d.conn.Close() }

func streamError(d *fakeDaemon, serial uint32) {
	var payload []byte
	payload = append(payload, xdrUint32(uint32(golibvirt.ErrOperationInvalid))...)
	payload = append(payload, xdrUint32(0)...)
	payload = append(payload, 0, 0, 0, 0)
	payload = append(payload, xdrUint32(1)...)
	payload = append(payload, xdrString("domain is not running")...)
	payload = append(payload, xdrUint32(2)...)
	d.send(procDomainScreenshot, socket.Stream, serial, socket.StatusError, payload)
}

func adapterOn(t *testing.T, end func(*fakeDaemon, uint32)) *Adapter {
	t.Helper()
	return adapterTo(t, &fakeDaemon{end: end})
}

func adapterTo(t *testing.T, d *fakeDaemon) *Adapter {
	t.Helper()
	client, server := net.Pipe()
	d.conn = server
	go d.serve()
	l := golibvirt.NewWithDialer(dialers.NewAlreadyConnected(client))
	if err := l.Connect(); err != nil {
		t.Fatalf("connect to fake daemon: %v", err)
	}
	t.Cleanup(func() { _ = client.Close() })
	return &Adapter{l: l}
}

type failingWriter struct{}

func (failingWriter) Write([]byte) (int, error) { return 0, errors.New("no space left on device") }

func TestScreenshotSniffsTheTypeWhenTheEndPacketIsEmpty(t *testing.T) {
	var out bytes.Buffer
	mime, err := adapterOn(t, endOfStream).Screenshot("vm1", &out)
	if err != nil || mime != "image/png" || !bytes.Equal(out.Bytes(), png) {
		t.Errorf("Screenshot = %q, %v, %d bytes", mime, err, out.Len())
	}
}

func TestScreenshotFailsWhenTheConnectionDrops(t *testing.T) {
	_, err := adapterOn(t, hangUp).Screenshot("vm1", io.Discard)
	if !errors.Is(err, golibvirt.ErrInterrupted) {
		t.Errorf("Screenshot error = %v, want ErrInterrupted", err)
	}
}

func TestACallAfterTheConnectionDropsReportsTheLostConnection(t *testing.T) {
	a := adapterOn(t, hangUp)
	_, _ = a.Screenshot("vm1", io.Discard)
	<-a.l.Disconnected()
	_, err := a.DomainState("vm1")
	want := "domain vm1: lost the connection to libvirt (libvirtd restarted?)"
	if err == nil || err.Error() != want || !failure.Is(err, failure.Failed) {
		t.Errorf("DomainState error = %v (%s), want %q", err, failure.KindOf(err), want)
	}
}

func TestScreenshotFailsWhenTheWriterFails(t *testing.T) {
	a := adapterOn(t, endOfStream)
	_, err := a.Screenshot("vm1", failingWriter{})
	if err == nil || err.Error() != "screenshot of vm1: no space left on device" {
		t.Errorf("Screenshot error = %v", err)
	}
	if _, err := a.Screenshot("vm1", io.Discard); err != nil {
		t.Errorf("the connection is unusable after a write error: %v", err)
	}
}

func TestScreenshotFailsOnALibvirtError(t *testing.T) {
	_, err := adapterOn(t, streamError).Screenshot("vm1", io.Discard)
	if !failure.Is(err, failure.Conflict) {
		t.Errorf("Screenshot error = %v (%s), want conflict", err, failure.KindOf(err))
	}
}

func neverEnd(*fakeDaemon, uint32) {}

// dials is a redial that gives an adapter on a daemon that ends its stream as
// the next of ends, and counts them.
func dials(t *testing.T, n *int, ends ...func(*fakeDaemon, uint32)) func() (*Adapter, error) {
	return func() (*Adapter, error) {
		end := ends[*n]
		*n++
		return adapterOn(t, end), nil
	}
}

func shortTimeout(t *testing.T) {
	old := screenshotTimeout
	screenshotTimeout = 200 * time.Millisecond
	t.Cleanup(func() { screenshotTimeout = old })
}

// TestScreenshotDialsAgainWhenAStreamHangs: a screenshot that never ends
// costs one connection, not the one of the adapter.
func TestScreenshotDialsAgainWhenAStreamHangs(t *testing.T) {
	shortTimeout(t)
	a, n := adapterOn(t, neverEnd), 0
	a.redial = dials(t, &n, neverEnd, endOfStream)
	var out bytes.Buffer
	mime, err := a.Screenshot("vm1", &out)
	if err != nil || mime != "image/png" || !bytes.Equal(out.Bytes(), png) || n != 2 {
		t.Errorf("Screenshot = %q, %v, %d bytes after %d connections, want the picture of the second", mime, err, out.Len(), n)
	}
}

func TestScreenshotGivesUpWhenEveryStreamHangs(t *testing.T) {
	shortTimeout(t)
	a, n := adapterOn(t, neverEnd), 0
	a.redial = dials(t, &n, neverEnd, neverEnd, neverEnd)
	if _, err := a.Screenshot("vm1", io.Discard); !failure.Is(err, failure.Timeout) || n != screenshotTries {
		t.Errorf("Screenshot = %v after %d connections, want timeout after %d", err, n, screenshotTries)
	}
}

func TestScreenshotOnItsOwnConnectionKeepsTheErrorKind(t *testing.T) {
	a, n := adapterOn(t, neverEnd), 0
	a.redial = dials(t, &n, streamError)
	if _, err := a.Screenshot("vm1", io.Discard); !failure.Is(err, failure.Conflict) || n != 1 {
		t.Errorf("Screenshot = %v after %d connections, want conflict after one", err, n)
	}
}

// TestPointerReportsWhatQEMURefuses: libvirt gives an error of QEMU as a
// reply, not as an error of its own.
func TestPointerReportsWhatQEMURefuses(t *testing.T) {
	if err := adapterTo(t, &fakeDaemon{monitor: `{"return":{},"id":"libvirt-1"}`}).MovePointer("vm1", 1, 2); err != nil {
		t.Errorf("MovePointer = %v", err)
	}
	refused := adapterTo(t, &fakeDaemon{monitor: `{"id":"libvirt-1","error":{"class":"GenericError","desc":"no such button"}}`})
	if err := refused.PressButton("vm1", "side", true); !failure.Is(err, failure.Failed) || !strings.Contains(err.Error(), "no such button") {
		t.Errorf("PressButton = %v, want the error of QEMU", err)
	}
}
