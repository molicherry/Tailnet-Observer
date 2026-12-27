// Package joinkey accepts only device auth keys. It has no persistence,
// diagnostic logging, network access or credential fallback.
package joinkey

import (
	"bytes"
	"errors"
)

var ErrInvalid = errors.New("a Tailscale node auth key is required")
var ErrUnavailable = errors.New("unable to start private enrollment")

const Limit = 256

// Consume accepts an ASCII node enrollment key once. Ownership of the
// mutable input passes to this function, even when validation fails.
func Consume(input []byte, apply func(string) error) error {
	defer clear(input)
	if !Valid(input) || apply == nil {
		return ErrInvalid
	}
	if apply(string(input)) != nil {
		return ErrUnavailable
	}
	return nil
}

// Valid only checks the local form. Acceptance is decided by the control
// server. Callers checking before a prompt still own and must clear input.
func Valid(input []byte) bool {
	const prefix = "tskey-" + "auth-"
	if len(input) > Limit || len(input) < len(prefix)+24 || !bytes.HasPrefix(input, []byte(prefix)) {
		return false
	}
	payload := input[len(prefix):]
	i := bytes.IndexByte(payload, '-')
	if i < 4 || i > 64 || len(payload)-i-1 < 16 {
		return false
	}
	for _, ch := range payload {
		if !(ch >= 'a' && ch <= 'z' || ch >= 'A' && ch <= 'Z' || ch >= '0' && ch <= '9' || ch == '-' || ch == '_') {
			return false
		}
	}
	return true
}
