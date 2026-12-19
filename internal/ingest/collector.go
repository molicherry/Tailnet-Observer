package ingest

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"regexp"

	"github.com/molicherry/Tailnet-Observer/pkg/protocol"
)

// Additional Lite clients never choose an existing collector or instance ID.
// Independent, domain-separated identifiers are scoped to the verified target,
// WhoIs source and a new per-profile random credential.
func CollectorIdentity(target protocol.NamespaceBinding, node string, digest [32]byte) (string, protocol.NamespaceBinding) {
	target.LocalNodeID = node
	target.InstanceID = "lite-enrollment-v1"
	m := hmac.New(sha256.New, digest[:])
	m.Write([]byte("observer/lite/v1/" + target.Key()))
	sum := m.Sum(nil)
	target.InstanceID = "li-" + hex.EncodeToString(sum[16:])
	return "lc-" + hex.EncodeToString(sum[:16]), target
}

var collectorID = regexp.MustCompile("^lc-[0-9a-f]{32}$")

func ValidCollectorID(id string) bool {
	return collectorID.MatchString(id)
}

// The response proves which routing scope and source the pinned service saw.
// This is a consistency check inside an already verified private channel,
// never an alternative to peer authentication or certificate verification.
func CollectorProof(target protocol.NamespaceBinding, node, challenge string) string {
	target.LocalNodeID = node
	target.InstanceID = "lite-enrollment-v1"
	sum := sha256.Sum256([]byte("observer/verify/v1/" + target.Key() + "/" + challenge))
	return hex.EncodeToString(sum[:])
}
