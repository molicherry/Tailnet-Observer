package relaysurvey

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"strings"

	"github.com/molicherry/Tailnet-Observer/internal/ingest"
)

// Comparison holds one voluntarily shared, untrusted record. It is never
// used to identify a device for authorization or to select a route.
type Comparison struct {
	Group       string   `json:"group"`
	Origin      string   `json:"origin"`
	Relays      []string `json:"relays"`
	Observation Report   `json:"observation"`
}

func ValidCode(code string) bool {
	if len(code) != 32 || strings.ToLower(code) != code || strings.Trim(code, "0") == "" {
		return false
	}
	_, err := hex.DecodeString(code)
	return err == nil
}

func (r Report) Valid(n int) bool {
	b, err := json.Marshal(r)
	if err != nil {
		return false
	}
	_, ok := ParseReport(b, n)
	return ok
}

// Compare produces only the same-network, same-round references, never
// the comparison code itself. Positions follow the user's original order.
func (r Report) Compare(code, network, self string, sites []string) (Comparison, bool) {
	if !ValidCode(code) || !ingest.ValidID(network) || !ingest.ValidID(self) || len(sites) != len(r.Sites) || !r.Valid(len(sites)) {
		return Comparison{}, false
	}
	hash := func(kind, id string) string {
		sum := sha256.Sum256([]byte("observer/private-survey/v1\x00" + kind + "\x00" + code + "\x00" + network + "\x00" + id))
		return hex.EncodeToString(sum[:16])
	}
	data := Comparison{Group: hash("group", ""), Origin: hash("node", self), Observation: r}
	seen := map[string]bool{self: true}
	for _, id := range sites {
		if !ingest.ValidID(id) || seen[id] {
			return Comparison{}, false
		}
		seen[id] = true
		data.Relays = append(data.Relays, hash("node", id))
	}
	return data, true
}
