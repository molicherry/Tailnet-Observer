[English](SECURITY.md) | [简体中文](docs/zh-CN/SECURITY.md)

# Security Policy & Threat Boundaries

This document summarizes the security trust boundaries, credential handling rules, and vulnerability response SLA for Tailnet Observer. The authoritative specification resides in [PRD.md](PRD.md) Sections 8 and 11.4.

---

## 1. Core Trust Boundaries

| Component / Domain | Identity & Network Boundary | Mandatory Security Constraints |
|---|---|---|
| **Observer Server** | Standalone Tailnet `tsnet` node; Scheme A (Tailnet HTTP default) or Scheme C (custom domain public-CA HTTPS) | No public listener by default; Scheme A requires verified Tailnet path + `server_node_id` binding; holds no control-plane write credentials or DERP approval authority (`T52`, `T54`) |
| **Tunnel Origin (Optional)** | Enabled only when the user explicitly turns on Public Web or Public Fallback Telemetry; isolated `observer-origin` network for `cloudflared` only | Separate routing and auth middleware from `tsnet` Listener; fallback telemetry accepts bounded batches only from previously Tailnet-bound Agents (never initial registration, token issuance, policy pull, or diagnostics); ignores spoofed forwarding headers (`T76`) |
| **DERP Manager** | Separate process/container, separate SQLite DB, separate Tailnet identity | **Strictly forbidden from public exposure or Tunnel Origin**; high-risk approvals allowed only via Manager's own Tailnet public-CA HTTPS page or local host CLI (`D10`, `T70`) |
| **DERP Runner** | Restricted executor on managed DERP VPS hosts; pulls tasks from Manager | **No public management port**; allowlisted actions only, bound to resource ID, version, digest, and deadline; enforces `T80` timeout auto-rollback (`T48`, `T71`, `T80`) |
| **Agent Embedded (Mihomo/FlClash)** | Reuses host `tsnet` instance; configured directly via user-trusted private subscriptions or local config | **Subscription Trust Model (`D07`/`T73`/`T81`)**: user-trusted subscriptions may carry `observer` config & Agent Token and optional `inbounds` TCP loopback forwarding rules (not isolated against malicious subscriptions); **Hard Isolation**: bound credentials and queues are strictly scoped per `(server_node_id, tailnet_id, node, instance)` and never forwarded across target changes; `inbounds` targets are restricted to literal loopback IPs only (`127.0.0.0/8`/`::1`), hostnames/LAN/WAN/`allow-lan`/Tailscale Funnel are forbidden, and loopback dials bypass proxy groups/TUN (`T81`, `AT35`) |

---

## 2. Credential & TLS Rules (`T40`, `T54`, `8.3`)

- **Strict Credential Separation**: Tailscale Auth Keys, Observer Agent Tokens / `bootstrap_token`, Server user passwords/TOTP, Manager approval credentials, Tailscale OAuth Clients, and DNS-01 Zone tokens MUST NOT be reused across roles.
- **Sensitive Allowlist Redaction**: Private keys, Auth/Preauth Keys, proxy credentials, subscription URLs/secrets, full raw configs, business payloads, and unredacted logs MUST NEVER enter telemetry events, general queues, monitoring databases, or diagnostic exports.
- **No TLS Downgrade / No Private CA**: Scheme C and all public endpoints MUST verify full certificate chains, hostnames (SNI), and validity (`InsecureSkipVerify` is strictly prohibited in production code and enforced by [test/arch/boundary_test.go](test/arch/boundary_test.go)). Observer does not add private CA management or require modifying Android system CAs.
- **Third-Party & CT Disclosure**: Scheme C public-CA certificates appear in public Certificate Transparency (CT) logs; enabling Cloudflare Tunnel or P1 external Webhooks routes corresponding payloads through third-party infrastructure. Both MUST be disclosed to users prior to activation.

---

## 3. Vulnerability Disclosure & Response SLA (`PRD 11.4`)

- **Do NOT disclose unpatched high-severity vulnerabilities in public GitHub Issues.**
- Until GitHub Private Vulnerability Reporting is enabled on the repository, report vulnerabilities privately to the project maintainer channel published with official releases.
- **Target Response SLA**:
  - **Within 24 hours**: Acknowledge receipt and complete initial impact triage.
  - **Promptly**: Publish affected versions, temporary mitigations, or disablement flags.
  - **Within 7 days (target)**: Release a verifiable security fix (subject to upstream Tailscale / Mihomo / FlClash patch availability where upstream code is affected); if delayed, publish the reason and interim mitigation without false assurances.
