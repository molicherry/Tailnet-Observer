package ingest

import "time"

const FallbackLifetime = time.Hour

// FallbackGrant is returned only on the verified private listener. Its token
// must not be logged, joined to a batch or persisted with the outbox.
type FallbackGrant struct {
	Host      string `json:"host"`
	Agent     string `json:"agent_id"`
	Namespace string `json:"namespace"`
	Token     string `json:"token"`
}

func (FallbackGrant) String() string   { return "private fallback authorization" }
func (FallbackGrant) GoString() string { return "private fallback authorization" }
