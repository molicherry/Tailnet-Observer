# Tailnet Observer `vX.Y.Z`

> **Release Stage Notice**: Replace this placeholder with release status (`alpha`/`beta`/`rc` pre-release vs `v1.0.0` GA) and link to the compatibility matrix (`T57`). Do NOT mark any `P1` feature as supported before its acceptance gates pass.

---

## Which File Do I Download? / 我该下载哪个？

Start by deploying **1× `observer-server`**, then use the Server Web UI (**Agents → Add Device** or **DERP → Add VPS**) to get the exact download link, checksum command, and scoped configuration.

| Your Scenario / Device | Download / Use | Notes |
|---|---|---|
| **1. Control Server (Required, 1 host)** | `docker compose` (`observer-server`) | Core monitoring, diagnostics, Web UI. Add `--profile derp` if deploying `observer-derp-manager` |
| **2. Existing official Tailscale (keep VPN untouched)** | `observer-agent-lite_vX.Y.Z_<os>_<arch>.*` | Lightweight read-only LocalAPI collector (`linux/amd64`, `linux/arm64`, `windows/amd64`, Docker) |
| **3. Replace official Tailscale (full per-peer/path metrics)** | Windows: `Observer-Setup-vX.Y.Z-x64.exe` (or `.msi`)<br>Linux/Docker: `observer-agent-full_vX.Y.Z_<os>_<arch>.*` | Includes patched Tailscale core; Windows bundles Microsoft WHQL-signed `wintun.dll` |
| **4. FlClash / Mihomo proxy nodes** | Android: `FlClash-Observer-vX.Y.Z-arm64-v8a.apk`<br>Standalone Mihomo: `mihomo-observer_vX.Y.Z_<os>_<arch>.*` | Reuses existing outbound `tsnet`; zero FlClash UI changes (`D07`). Linked from Phase 3B GPL Fork releases when split |
| **5. Dedicated self-hosted DERP VPS (Optional)** | `observer-derp-runner_vX.Y.Z_linux_<arch>.tar.gz` | **Install ONLY on managed DERP VPS hosts** (includes matching-revision `derper` & verification `tailscaled` bundle) |
| **6. Standalone CLI / `doctor` diagnostics** | `observer-cli_vX.Y.Z_<os>_<arch>.*` | Also bundled inside full client packages |

---

## Grouped Release Assets

### Control Plane & Management (`Linux amd64 / arm64`)
- `observer-server_vX.Y.Z_linux_amd64.tar.gz` / `observer-server_vX.Y.Z_linux_arm64.tar.gz` (plus container images)
- `observer-derp-manager_vX.Y.Z_linux_amd64.tar.gz` / `observer-derp-manager_vX.Y.Z_linux_arm64.tar.gz` (plus container images)
- `observer-derp-runner_vX.Y.Z_linux_amd64.tar.gz` / `observer-derp-runner_vX.Y.Z_linux_arm64.tar.gz`

### Client Agents & Desktop
- `observer-agent-lite_vX.Y.Z_linux_amd64.tar.gz` / `linux_arm64.tar.gz` / `windows_amd64.zip`
- `observer-agent-full_vX.Y.Z_linux_amd64.tar.gz` / `linux_arm64.tar.gz`
- `Observer-Setup-vX.Y.Z-x64.exe` (or `.msi`)
- `observer-cli_vX.Y.Z_linux_amd64.tar.gz` / `linux_arm64.tar.gz` / `windows_amd64.zip`

### Embedded Proxy & Android (Upstream GPL-3.0 Derivatives)
- `mihomo-observer` (`vX.Y.Z` pinned commit / release link)
- `FlClash-Observer-vX.Y.Z-arm64-v8a.apk` (pinned commit / release link)

---

## Verification, Signing & Compliance (`PRD 11.4` / `T56`)

- **Checksums & Signed Manifest**: Always verify artifacts against `SHA256SUMS` and the detached signed release manifest (`RELEASE_MANIFEST.txt.sig`) using the published trusted public key.
- **Windows Unsigned App Notice**: `Observer-Setup-vX.Y.Z-x64.exe` (application layer) is distributed unsigned alongside `SHA256SUMS` + the signed release manifest; Windows SmartScreen may warn on first run. Kernel networking uses upstream Microsoft WHQL-signed `wintun.dll`. Never disable Windows security protections.
- **Android APK Signing**: `FlClash-Observer-vX.Y.Z-arm64-v8a.apk` is signed with the project's independent Release Keystore.
- **SBOM & Source Archives**: Includes CycloneDX/SPDX `SBOM`, compatibility matrix (`T57`), pinned upstream commits, and full corresponding source/build scripts for GPL-3.0 derivatives (`mihomo-observer` / `FlClash-Observer`).
