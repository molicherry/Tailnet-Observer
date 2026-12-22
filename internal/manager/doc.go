// Package manager implements the independent DERP Manager domain: plan
// verification, independent Tailnet HTTPS/CLI approvals, Official Policy
// HuJSON/ETag conditional publishing, Patch export, and Runner orchestration.
//
// Boundary rule: internal/manager MUST NOT import internal/server and MUST NOT
// be exposed to the public internet or Tunnel Origin (PRD D10, T52, T70, T80).
package manager
