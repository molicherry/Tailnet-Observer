package protocol

// Registration describes a pre-authorized instance. The server matches all
// fields to the credential and the independently identified Tailnet peer.
// Credentials must be sent separately in the Authorization header.
type Registration struct {
	SchemaVersion      int            `json:"schema_version"`
	AgentID            string         `json:"agent_id"`
	InstanceID         string         `json:"instance_id"`
	TargetNamespaceKey string         `json:"target_namespace_key"`
	Binding            TailnetBinding `json:"binding"`
}
