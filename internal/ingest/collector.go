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
	return WriterIdentity(target, node, digest, false)
}

// WriterIdentity uses distinct HMAC domains for the same physical device.
// The private listener independently derives the mode from the approved grant.
func WriterIdentity(target protocol.NamespaceBinding, node string, digest [32]byte, full bool) (string, protocol.NamespaceBinding) {
	target.LocalNodeID = node
	mode, agent, instance := "lite", "lc-", "li-"
	if full {
		mode, agent, instance = "full", "fc-", "fi-"
	}
	target.InstanceID = mode + "-enrollment-v1"
	m := hmac.New(sha256.New, digest[:])
	m.Write([]byte("observer/" + mode + "/v1/" + target.Key()))
	sum := m.Sum(nil)
	target.InstanceID = instance + hex.EncodeToString(sum[16:])
	return agent + hex.EncodeToString(sum[:16]), target
}

var collectorID = regexp.MustCompile("^[lf]c-[0-9a-f]{32}$")

func ValidCollectorID(id string) bool {
	return collectorID.MatchString(id)
}

func FullCollector(id string) bool {
	return ValidCollectorID(id) && id[0] == 'f'
}

func WriterMode(id string) protocol.AgentMode {
	if FullCollector(id) {
		return protocol.AgentModeFull
	}
	return protocol.AgentModeLite
}

// The response proves which routing scope and source the pinned service saw.
// This is a consistency check inside an already verified private channel,
// never an alternative to peer authentication or certificate verification.
func CollectorProof(target protocol.NamespaceBinding, node, challenge string) string {
	return WriterProof(target, node, challenge, false)
}

func WriterProof(target protocol.NamespaceBinding, node, challenge string, full bool) string {
	target.LocalNodeID = node
	target.InstanceID = "lite-enrollment-v1"
	if full {
		target.InstanceID = "full-enrollment-v1"
	}
	sum := sha256.Sum256([]byte("observer/verify/v1/" + target.Key() + "/" + challenge))
	return hex.EncodeToString(sum[:])
}
