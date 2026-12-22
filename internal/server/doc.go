// Package server implements the Observer Server domain: agent registration,
// telemetry ingestion, diagnostics querying, optional isolated Tunnel Origin
// handling, and read-only/plan-submission integration with DERP Manager.
//
// Boundary rule: internal/server MUST NOT import internal/manager or
// internal/runner and MUST NOT hold control-plane write credentials (PRD D10, T52).
package server
