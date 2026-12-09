// Package sdk provides the shared non-blocking Observer SDK used by Agent
// Lite, Agent Full, and Agent Embedded (Mihomo/FlClash).
//
// Phase 0 scaffold: the SDK must never block VPN/proxy data paths or mutate
// routing, DNS, TUN, or NAT traversal decisions (PRD D04, D07, T26, T45).
package sdk
