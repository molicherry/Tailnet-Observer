// Package sdk provides the shared non-blocking Observer SDK for Agent Lite,
// Agent Full, and Agent Embedded (Mihomo/FlClash).
//
// Invariants enforced by AGENTS.md and test/arch/boundary_test.go:
//   - Only imports Go standard library packages and pkg/protocol (never internal/*).
//   - Observation hooks MUST be read-only and non-blocking; zero disk/network I/O under locks.
//   - Never mutates VPN/proxy routing, DNS, TUN, or NAT traversal decisions.
//   - Never calls (*tsnet.Server).Sys(); uses formal MagicSock and SystemDial injection interfaces.
//   - Strictly enforces Scheme A/C TLS verification (zero InsecureSkipVerify or HTTP downgrade).
//
// PRD baseline: D04, D06, D07, T11, T26, T37, T40, T45, T54, T67, T73, T77, T78, T79; ADR-0003.
package sdk
