// Package sessionecho binds a Linux user's local decision to a single
// boot, host, peer and Full writer. A choice cannot contain a command,
// network destination, credential or an interval.
package sessionecho

import (
	"crypto/sha256"
	"encoding/hex"
	"strings"

	"github.com/molicherry/Tailnet-Observer/internal/ingest"
	"github.com/molicherry/Tailnet-Observer/pkg/protocol"
)

const Size = 128

func digest(parts ...string) string {
	sum := sha256.Sum256([]byte(strings.Join(parts, "\x00")))
	return hex.EncodeToString(sum[:])
}

func Valid(record string) bool {
	if len(record) != Size || strings.ToLower(record) != record {
		return false
	}
	_, err := hex.DecodeString(record)
	return err == nil
}

func device(boot, network, local, peer string) string {
	if len(boot) != 36 || !ingest.ValidID(network) || !ingest.ValidID(local) || !ingest.ValidID(peer) || local == peer {
		return ""
	}
	return digest("observer-local-echo-v1", boot, network, local, peer)
}

// MatchesDevice is for the unprivileged local display only. The writer
// always checks the second half independently before arming a probe.
func MatchesDevice(record, boot, network, local, peer string) bool {
	return Valid(record) && record[:64] == device(boot, network, local, peer)
}

func Bind(boot string, ns protocol.NamespaceBinding, writer, peer string) string {
	part := device(boot, ns.TailnetID, ns.LocalNodeID, peer)
	if part == "" || ns.Validate() != nil || !ingest.FullCollector(writer) || peer == ns.ServerNodeID {
		return ""
	}
	return part + digest("observer-writer-echo-v1", part, ns.Key(), writer)
}
