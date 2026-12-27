package joinkey

import (
	"bytes"
	"errors"
	"strings"
	"testing"
)

func TestCredentialUseIsSingleAndRedacted(t *testing.T) {
	key := "tskey-" + "auth-" + strings.Repeat("q", 16) + "-" + strings.Repeat("z", 32)
	for _, v := range []string{"", key + "\n", key + " ", key[:18], strings.Replace(key, "auth", "api", 1), strings.Replace(key, "auth", "client", 1), key + "?x", key + strings.Repeat("1", Limit)} {
		data := []byte(v)
		if err := Consume(data, func(string) error { t.Fatal("unexpected callback"); return nil }); err != ErrInvalid || !bytes.Equal(data, make([]byte, len(data))) {
			t.Fatal("invalid credential not cleared")
		}
	}
	for _, fail := range []bool{false, true} {
		data := []byte(key)
		calls := 0
		err := Consume(data, func(s string) error {
			if s != key {
				t.Fatal("changed credential")
			}
			calls++
			if fail {
				return errors.New(s)
			}
			return nil
		})
		if fail && err != ErrUnavailable || !fail && err != nil || calls != 1 || !bytes.Equal(data, make([]byte, len(data))) {
			t.Fatal("unexpected result or input retained")
		}
	}
}
