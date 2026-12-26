// Package androidfull adapts one application-owned tunnel to the platform.
// The JNI layer serializes commands. Device and the writer are concurrent.
package androidfull

import (
	"errors"
	"io"
	"os"
	"sync"

	"github.com/tailscale/wireguard-go/tun"
)

const MTU = 1280

// Device outlives individual Android VPN file descriptors. The engine starts
// before login and can reattach after a change of peer addresses. No packet
// queue is kept while Android has no matching tunnel.
type Device struct {
	shares   driveFS
	platform platformNetwork
	mu       sync.Mutex
	file     *os.File
	closed   bool
	changed  chan struct{}
	events   chan tun.Event
}

var _ tun.Device = (*Device)(nil)

func NewDevice() *Device {
	d := &Device{changed: make(chan struct{}), events: make(chan tun.Event, 1)}
	d.events <- tun.EventUp
	return d
}
func (d *Device) File() *os.File           { return nil }
func (d *Device) MTU() (int, error)        { return MTU, nil }
func (d *Device) Name() (string, error)    { return "observer-android", nil }
func (d *Device) BatchSize() int           { return 1 }
func (d *Device) Events() <-chan tun.Event { return d.events }
func (d *Device) Close() error             { return d.replace(nil, true) }
func (d *Device) replace(next *os.File, closing bool) error {
	d.mu.Lock()
	if d.closed {
		d.mu.Unlock()
		if next != nil {
			return errors.Join(os.ErrClosed, next.Close())
		}
		return nil
	}
	prev := d.file
	d.file = next
	close(d.changed)
	if closing {
		d.closed = true
		close(d.events)
	} else {
		d.changed = make(chan struct{})
	}
	d.mu.Unlock()
	if prev != nil {
		return prev.Close()
	}
	return nil
}
func (d *Device) current() (*os.File, <-chan struct{}, bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.file, d.changed, d.closed
}
func (d *Device) Read(slab []byte, packets []tun.ReadPacket) (int, error) {
	const gap = tun.ReadPacketSpacing
	if len(packets) == 0 || len(slab) < MTU+2*gap {
		return 0, io.ErrShortBuffer
	}
	for {
		f, changed, closed := d.current()
		if closed {
			return 0, os.ErrClosed
		}
		if f == nil {
			<-changed
			continue
		}
		n, err := f.Read(slab[gap : len(slab)-gap])
		// Never deliver a packet from a retired Android interface.
		if latest, _, _ := d.current(); latest != f {
			continue
		}
		if err != nil {
			return 0, err
		}
		if n == 0 {
			return 0, io.ErrUnexpectedEOF
		}
		packets[0] = tun.ReadPacket{Offset: gap, Size: n}
		return 1, nil
	}
}
func (d *Device) Write(bufs [][]byte, offset int) (int, error) {
	f, _, closed := d.current()
	if closed {
		return 0, os.ErrClosed
	}
	// Control-plane startup and netstack endpoints do not require a system
	// interface. Never block the VPN waiting for user approval or collect data.
	if f == nil {
		return 0, os.ErrNotExist
	}
	for i, b := range bufs {
		if offset < 0 || offset >= len(b) {
			return i, io.ErrShortBuffer
		}
		n, err := f.Write(b[offset:])
		if err != nil {
			return i, err
		}
		if n != len(b)-offset {
			return i, io.ErrShortWrite
		}
	}
	return len(bufs), nil
}
