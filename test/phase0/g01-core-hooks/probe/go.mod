module github.com/molicherry/Tailnet-Observer/test/phase0/g01-core-hooks/probe

go 1.27.4

require tailscale.com v1.106.4

// This module MUST be pointed at the patched upstream before building:
//
//   go mod edit -replace=tailscale.com=/path/to/tailscale-with-g01-patch
//
// The replacement is intentionally not committed: an absolute local path is not
// reproducible across machines, and the pinned commit lives in ADR-0001.
// See README.md for the full procedure.
