package ingest

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"net/netip"
	"strings"

	"github.com/molicherry/Tailnet-Observer/pkg/protocol"
)

// Direct Embedded tokens carry the stable network ID missing from older
// LocalAPI versions. They are credentials, not telemetry or proof of a peer.
// The recipient must ALSO verify its live peer and the WhoIs challenge.
const embeddedPrefix = "obs_agent_e1_"
const invitationPrefix = "obs_boot_e1_"

var ErrEmbeddedBinding = errors.New("embedded identity or private target mismatch")

type EmbeddedGrant struct {
	Agent     string
	Namespace protocol.NamespaceBinding
	Address   string
	Bearer    protocol.SecretString
}

func embeddedGrant(target protocol.NamespaceBinding, addr, node string, seed []byte, bootstrap bool) (EmbeddedGrant, []byte, error) {
	target.LocalNodeID, target.InstanceID = node, "embedded-enrollment-v1"
	ip, err := netip.ParseAddr(addr)
	u := Target(target)
	if err != nil || !protocol.IsTailnetIP(ip) || ip.Is4In6() || ip.String() != addr || node == target.ServerNodeID || u == nil ||
		u.String() != target.ServerURL || u.Path != "" || u.RawPath != "" || strings.ContainsAny(target.ServerURL, "?#") || len(seed) != 32 {
		return EmbeddedGrant{}, nil, ErrEmbeddedBinding
	}
	if u.Scheme == "http" && u.Hostname() != addr {
		return EmbeddedGrant{}, nil, ErrEmbeddedBinding
	}
	if _, err := netip.ParseAddr(u.Hostname()); u.Scheme == "https" && err == nil {
		return EmbeddedGrant{}, nil, ErrEmbeddedBinding
	}
	// Separate keys for the local configuration check and the on-wire secret.
	domain := "observer/embedded/v1/"
	if bootstrap {
		domain = "observer/embedded/invitation/v1/"
	}
	derive := func(label string) []byte {
		mac := hmac.New(sha256.New, seed)
		mac.Write([]byte(domain + label + "/" + target.Key() + "/" + addr))
		return mac.Sum(nil)
	}
	bearer := hex.EncodeToString(derive("writer"))
	agent, ns := IdentityForMode(target, node, sha256.Sum256([]byte(bearer)), protocol.AgentModeEmbedded)
	return EmbeddedGrant{Agent: agent, Namespace: ns, Address: addr, Bearer: protocol.NewSecretString(bearer)}, derive("binding"), nil
}

// IssueEmbedded runs on the machine or in the local administrator's CLI.
// The seed never enters the grant store, queue, registration body or logs.
func IssueEmbedded(target protocol.NamespaceBinding, addr, node string) (protocol.SecretString, EmbeddedGrant, error) {
	return issueEmbedded(target, addr, node, embeddedPrefix)
}

// IssueInvitation provides only the proof for a one-time request. The
// eventual writer uses a separate, device-generated random credential.
func IssueInvitation(target protocol.NamespaceBinding, addr, node string) (protocol.SecretString, EmbeddedGrant, error) {
	return issueEmbedded(target, addr, node, invitationPrefix)
}

func issueEmbedded(target protocol.NamespaceBinding, addr, node, prefix string) (protocol.SecretString, EmbeddedGrant, error) {
	var seed [32]byte
	rand.Read(seed[:])
	defer clear(seed[:])
	g, tag, err := embeddedGrant(target, addr, node, seed[:], prefix == invitationPrefix)
	if err != nil {
		return protocol.SecretString{}, EmbeddedGrant{}, err
	}
	raw := append([]byte(target.TailnetID+"\x00"+addr+"\x00"), seed[:]...)
	raw = append(raw, tag...)
	defer clear(raw)
	return protocol.NewSecretString(prefix + base64.RawURLEncoding.EncodeToString(raw)), g, nil
}

// BindEmbedded accepts only the direct token for this exact route and node.
// The IP pin may come from the token when no explicit pin is configured.
func BindEmbedded(token protocol.SecretString, origin, server, addr, node string) (EmbeddedGrant, error) {
	return bindEmbedded(token, origin, server, addr, node, embeddedPrefix)
}

func BindInvitation(token protocol.SecretString, origin, server, addr, node string) (EmbeddedGrant, error) {
	return bindEmbedded(token, origin, server, addr, node, invitationPrefix)
}

// InvitationID is a public handle. It cannot authorize any operation.
func InvitationID(target protocol.NamespaceBinding, node string, proof [32]byte) string {
	id, _ := IdentityForMode(target, node, proof, protocol.AgentModeEmbedded)
	return "eb-" + id[3:]
}

func ValidInvitation(id string) bool {
	return strings.HasPrefix(id, "eb-") && EmbeddedCollector("ec-"+id[3:])
}

func bindEmbedded(token protocol.SecretString, origin, server, addr, node, prefix string) (EmbeddedGrant, error) {
	enc, ok := strings.CutPrefix(token.Value(), prefix)
	if !ok || len(enc) > 384 || strings.ContainsAny(enc, "\r\n") {
		return EmbeddedGrant{}, ErrEmbeddedBinding
	}
	data, err := base64.RawURLEncoding.Strict().DecodeString(enc)
	defer clear(data)
	if err != nil || len(data) < 68 {
		return EmbeddedGrant{}, ErrEmbeddedBinding
	}
	n := len(data) - 64
	network, pin, ok := strings.Cut(string(data[:n-1]), "\x00")
	if !ok || data[n-1] != 0 || addr != "" && addr != pin {
		return EmbeddedGrant{}, ErrEmbeddedBinding
	}
	mode := protocol.TransportModeSchemeCPublicDomainHTTPS
	if strings.HasPrefix(origin, "http://") {
		mode = protocol.TransportModeSchemeATailnetHTTP
	}
	target := protocol.NamespaceBinding{ServerURL: origin, ServerNodeID: server, TailnetID: network, Channel: mode}
	g, tag, err := embeddedGrant(target, pin, node, data[n:n+32], prefix == invitationPrefix)
	if err != nil || !hmac.Equal(data[n+32:], tag) {
		g.Bearer.Clear()
		return EmbeddedGrant{}, ErrEmbeddedBinding
	}
	return g, nil
}
