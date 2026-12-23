package windowsfull

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"strings"
	"testing"
)

func TestCurrentHandoffBoundToMigration(t *testing.T) {
	id, image, node := strings.Repeat("1", 32), strings.Repeat("3", 64), "fixture-node"
	fingerprint := sha256.Sum256([]byte(node))
	stored := []byte("opaque synthetic bytes")
	digest := sha256.Sum256(stored)
	for _, kind := range []string{"file", "tpm"} {
		for _, slot := range []int{0, 1} {
			header := []byte("TOH1" + kind[:1] + id + strings.Repeat("2", 64) + image + hex.EncodeToString(fingerprint[:]))
			record := append(header, make([]byte, 2*sha256.Size)...)
			copy(record[len(header)+slot*sha256.Size:], digest[:])
			matches := func(input []byte) bool { return matchesLiveHandoff(input, kind, id, image, node, stored) }
			if !matches(record) {
				t.Fatal("lost current write", kind, slot)
			}
			if matches(record[:len(record)-1]) || matches(append(bytes.Clone(record), 0)) || matches(nil) ||
				matchesLiveHandoff(record, "", id, image, node, stored) ||
				matchesLiveHandoff(record, kind, id, image, "another", stored) ||
				matchesLiveHandoff(record, kind, id, image, node, []byte("older")) ||
				matchesLiveHandoff(record, kind, id, image, node, nil) {
				t.Fatal("receipt not bound to exact write")
			}
			for _, pos := range []int{0, 4, 5, 36, 37, 100, 101, 164, 165, 228, len(header) + slot*sha256.Size} {
				bad := bytes.Clone(record)
				bad[pos] ^= 0xff
				if matches(bad) {
					t.Fatal("undetected mismatch", kind, slot, pos)
				}
			}
		}
	}
	for _, bad := range []string{"", "one", strings.Repeat("A", 32), id + "/x", id[:31], id[:30] + "..", id[:30] + "/."} {
		if ownershipID(bad) {
			t.Fatal("invalid run id")
		}
	}
}
