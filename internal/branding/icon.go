// Package branding supplies the application icon shared with the private
// dashboard. Change web/public/observer.svg and run node web/icons.mjs to
// regenerate the multi-resolution icon. Never load it from the working dir.
package branding

import (
	_ "embed"
	"encoding/binary"
)

//go:embed observer.ico
var icon []byte

func WindowsIcon() []byte { return append([]byte(nil), icon...) }

// PNG returns the smallest available image at least as wide as the
// destination. Prefer downsampling to upsampling on high-DPI monitors.
func PNG(size int) []byte {
	n := int(binary.LittleEndian.Uint16(icon[4:]))
	for i := 0; i < n; i++ {
		e := icon[6+16*i:]
		width := int(e[0])
		if width != 0 && width < size {
			continue
		}
		length, offset := binary.LittleEndian.Uint32(e[8:]), binary.LittleEndian.Uint32(e[12:])
		return append([]byte(nil), icon[offset:offset+length]...)
	}
	return nil
}
