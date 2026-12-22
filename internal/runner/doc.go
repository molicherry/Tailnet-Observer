// Package runner implements the allowlisted DERP Runner executed on managed
// DERP VPS hosts, including same-revision tailscaled verification lifecycle and
// T80 Dead Man's Switch timeout auto-rollback.
//
// Boundary rule: internal/runner rejects arbitrary shell execution and arbitrary
// file/container operations (PRD T48, T71, T72, T80).
package runner
