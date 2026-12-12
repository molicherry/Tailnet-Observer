// Package protocol defines frozen v1 telemetry envelopes, enumerations,
// capability matrices, T40 redaction, T77 bidirectional clock estimation, T78
// arbitration & counter deduplication helpers, netaddr validators, and
// decoupled observer/inbound configurations for Tailnet Observer.
//
// Layer purity invariant (test/arch/boundary_test.go):
//   - Only depends on the Go standard library.
//   - Must NEVER import internal/* or pkg/sdk.
//
// PRD baseline: D04, D06, D07, T11, T26, T31, T33, T37, T40, T44, T45, T54,
// T67, T73, T77, T78, T79, T81; ADR-0003.
package protocol
