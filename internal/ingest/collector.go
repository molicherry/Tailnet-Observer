package ingest

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"regexp"

	"github.com/molicherry/Tailnet-Observer/pkg/protocol"
)

// Enrolling clients never choose an existing collector or instance ID.
// Independent, domain-separated identifiers are scoped to the verified target,
// WhoIs source and a new per-profile random credential.
func CollectorIdentity(target protocol.NamespaceBinding, node string, digest [32]byte) (string, protocol.NamespaceBinding) {
	return WriterIdentity(target, node, digest, false)
}

// WriterIdentity uses distinct HMAC domains for the same physical device.
// The private listener independently derives the mode from the approved grant.
func WriterIdentity(target protocol.NamespaceBinding, node string, digest [32]byte, full bool) (string, protocol.NamespaceBinding) {
	mode := protocol.AgentModeLite
	if full {
		mode = protocol.AgentModeFull
	}
	return IdentityForMode(target, node, digest, mode)
}

func domain(m protocol.AgentMode) (string, string, string) {
	switch m {
	case protocol.AgentModeLite:
		return "lite", "lc-", "li-"
	case protocol.AgentModeFull:
		return "full", "fc-", "fi-"
	case protocol.AgentModeEmbedded:
		return "embedded", "ec-", "ei-"
	}
	return "", "", ""
}

func IdentityForMode(target protocol.NamespaceBinding, node string, digest [32]byte, m protocol.AgentMode) (string, protocol.NamespaceBinding) {
	mode, agent, instance := domain(m)
	if mode == "" {
		return "", protocol.NamespaceBinding{}
	}
	target.LocalNodeID = node
	target.InstanceID = mode + "-enrollment-v1"
	mac := hmac.New(sha256.New, digest[:])
	mac.Write([]byte("observer/" + mode + "/v1/" + target.Key()))
	sum := mac.Sum(nil)
	target.InstanceID = instance + hex.EncodeToString(sum[16:])
	return agent + hex.EncodeToString(sum[:16]), target
}

var collectorID = regexp.MustCompile("^[lfe]c-[0-9a-f]{32}$")

func ValidCollectorID(id string) bool {
	return collectorID.MatchString(id)
}

func FullCollector(id string) bool {
	return ValidCollectorID(id) && id[0] == 'f'
}

func EmbeddedCollector(id string) bool {
	return ValidCollectorID(id) && id[0] == 'e'
}

// CoreCollector rejects Lite, including legacy pairing IDs. Both core modes
// require independent grants. Neither appears in the public Web view.
func CoreCollector(id string) bool {
	return ValidCollectorID(id) && (id[0] == 'f' || id[0] == 'e')
}

func WriterMode(id string) protocol.AgentMode {
	if EmbeddedCollector(id) {
		return protocol.AgentModeEmbedded
	}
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
	mode := protocol.AgentModeLite
	if full {
		mode = protocol.AgentModeFull
	}
	return ProofForMode(target, node, challenge, mode)
}

func ProofForMode(target protocol.NamespaceBinding, node, challenge string, m protocol.AgentMode) string {
	mode, _, _ := domain(m)
	if mode == "" {
		return ""
	}
	target.LocalNodeID = node
	target.InstanceID = mode + "-enrollment-v1"
	sum := sha256.Sum256([]byte("observer/verify/v1/" + target.Key() + "/" + challenge))
	return hex.EncodeToString(sum[:])
}
