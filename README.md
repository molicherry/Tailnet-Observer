[English](README.md) | [简体中文](docs/zh-CN/README.md)

<p align="center">
  <img src="web/public/observer.svg" width="72" height="72" alt="">
</p>
<h1 align="center">Tailnet Observer</h1>
<p align="center">A self-hosted dashboard for Tailscale connections, relay paths and traffic history.</p>
<p align="center">
  <a href="https://github.com/molicherry/Tailnet-Observer/actions/workflows/ci.yml"><img src="https://github.com/molicherry/Tailnet-Observer/actions/workflows/ci.yml/badge.svg?branch=main&amp;event=push" alt="CI on main"></a>
</p>
<p align="center">
  <a href="deploy/docker/README.en.md"><strong>Deploy with Docker</strong></a> ·
  <a href="docs/SYSTEMD.md">Linux installation</a> ·
  <a href="desktop/README.md">Windows client</a> ·
  <a href="COMPATIBILITY.md">Compatibility</a> ·
  <a href="UPGRADE.md">Upgrade</a> ·
  <a href="CHANGELOG.md">Changelog</a> ·
  <a href="CONTRIBUTING.md">Contribute</a> ·
  <a href="LICENSE">MIT License</a>
</p>

Which devices are talking to each other? Did a direct connection switch to DERP? How much data did a peer send and receive in the last interval? Tailnet Observer brings observations from multiple devices into one private map. Select a node to compare both directions, then open its history to see when the path changed.

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/images/topology-en-dark.png">
  <img src="docs/images/topology-en-light.png" alt="A selected device on the topology map. The connection card compares outbound relay observations with a direct IPv4 return path.">
</picture>

*Sample network with synthetic data. [See the network overview](docs/images/overview-en-light.png) · [Dark theme](docs/images/overview-en-dark.png)*

> **Development preview** · The current build targets official Tailscale. First-time setup needs a Linux receiver and a trusted Windows x64 device running Observer Lite on the same tailnet. See [release status](docs/PHASE3-EXIT-REVIEW.md) before changing an existing VPN.

## Get started

| I want to… | Start here |
| --- | --- |
| Run a dashboard, a VPN and a private relay | [Docker Compose](deploy/docker/README.en.md) · Linux amd64 or arm64, two images, five isolated roles |
| Add a relay on a second host | [Private relay guide](docs/PRIVATE-DERP.md) · one dashboard, locally approved management |
| Choose a path for one pair of Full clients | [Manual and automatic switching](docs/PRIVATE-PATH.md) · both endpoints opt in, with a fallback to the normal path |
| Use the Linux machine’s own VPN | [Native installation](docs/SYSTEMD.md) · reuses a running client or prepares Full on a clean x86_64 systemd host |
| Give the receiver a separate device identity | [Standalone Server](deploy/docker/README.en.md#standalone-server) · userspace networking, no TUN device required |
| Add a Windows or Linux device | [Collector setup](docs/PRIVATE-RUNTIME.md#多采集器接入) · approve each new writer in the dashboard |
| Try the standalone Android app | [Android Full preview](docs/ANDROID-FULL.md) · ARM64, Android 8 or later. The APK includes the same Tailscale 1.106.6 core revision as Windows Full. VPN consent and sign-in are separate steps. |
| Update Windows Full | [In-place upgrade guide](deploy/full/WINDOWS-MIGRATION.md#已确认的-full-更新) · the signed installer recognizes supported clean installs and migrated devices, with a 15-minute rollback window for core updates |
| Move existing collectors to another receiver | [Switch and roll back](docs/SERVER-MODES.md) · keep each destination’s credentials, queue and history separate |

### First run with Docker

1. **Choose your images.** [Build locally](deploy/docker/README.en.md#build-locally) from this checkout or use the pinned `images.env` from a [successful GHCR build](deploy/docker/README.en.md#use-ghcr-images). A Git push does not publish images. There is no `latest` tag.
2. **Sign in to Full.** In the [default Compose stack](deploy/docker/compose.yml), Server shares Full’s node and address. Choose browser sign-in or a dedicated Tailscale Auth Key in the hidden terminal prompt. The host VPN stays unchanged.
3. **Pair the reader and open the dashboard.** Follow the [two-terminal walkthrough](deploy/docker/README.en.md#pair-the-windows-reader). Open the verified private URL from the paired Windows device and approve the first browser on the server.
4. **Check the first report.** Enable **Settings → Collect on this receiver** to include the receiver itself. Check that the next sample advances. Use **Collectors** to add other devices.
5. **Check the relay.** The default stack shares Full’s network identity. [Verify `primary`](docs/PRIVATE-DERP.md#one-host) and open **Private relays** as an administrator. Forwarding needs a working tailnet connection. Deploying a relay alone leaves application routes and the DERP map unchanged.

The dashboard is embedded in Server. The default listener uses HTTP on TCP `8080` over a verified Tailscale connection. Keep the port private. [Optional HTTPS](docs/SCHEME-C-FIELD-TEST.md) uses your own domain and a publicly trusted certificate.

## What you can see

- **Topology and presence** — Search by machine name, IP or stable ID. Online status, key expiry, collector freshness and link activity have separate indicators.
- **Path history** — Compare direct IPv4, direct IPv6, Peer Relay and DERP by direction. A missing return observation stays unknown. Conflicting sources remain visible.
- **Traffic and quality** — See interval bytes and packets for application, monitoring and mixed links. With an updated Full core, the client and private dashboard estimate inbound tunnel loss from sequence gaps and show RTT and jitter from existing path heartbeats. Passive collection sends no extra probes. [Optional probes](docs/PROTOCOL.md#full-被动连接质量) report their own timeouts separately. The private dashboard shows [probe replies and timeouts in the same traffic interval](docs/PRIVATE-RUNTIME.md#用途统计) alongside the hourly rate. These measurements do not determine application loss.
- **Link diagnostics** — A Full collector can flag several direct links moving to DERP together, or incoming packets observed after a peer stopped reporting. Open the [evidence view](docs/PRIVATE-RUNTIME.md#按业务链路排查t8t10t37t46t77) to check timestamps and compare quality across a chosen change. These checks send no probes.
- **Local network evidence (development)** — See the [latest UDP replies and mapping observations](docs/PRIVATE-RUNTIME.md#本机底层网络) in Windows Full diagnostics or Linux Full `tailnet-observer status`. The page reads an existing check, issues no new probes and sends no router details to the server.
- **Private relay comparison (development)** — Run a [one-time check from two Full clients](docs/PRIVATE-DERP.md#compare-private-relays-from-two-full-clients) on Windows or Linux. Select the same sites at both ends and compare records in your browser. The check never changes your routing policy.
- **On-demand packet check (development)** — In Windows Full, open **Diagnostics and version → Peer check** with an approved collector running. On Linux Full, run `sudo /opt/observer-full/bin/tailnet-observer diagnose --confirm PEER_IPV4`. [Compare two small replies with a larger one](docs/PRIVATE-RUNTIME.md#本机单次体检) and optionally check system DNS for that device. Results stay local. These checks cannot establish physical MTU or application loss.
- **Private relay health** — See active sessions, received and forwarded traffic, refused connections and the age of the last report. Server can propose an action. An operator approves it locally on Manager.

<details>
<summary>Preview the network overview</summary>

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/images/overview-en-dark.png">
  <img src="docs/images/overview-en-light.png" alt="Network overview with 21 visible devices, path distribution and reporting status for one Lite and one Full collector.">
</picture>

</details>

## Choose a collector

| Mode | Best fit | What it reports |
| --- | --- | --- |
| [Lite](docs/PRIVATE-RUNTIME.md) | Keep an existing Windows or Linux Tailscale installation | Read-only snapshots of visible peers and selected paths. No per-path traffic counters |
| [Full](deploy/full/README.md) | [Windows Desktop](desktop/README.md) or an enhanced Linux VPN core | Path changes, per-peer byte and packet counters, optional measurements |
| [Android Full](docs/ANDROID-FULL.md) | Standalone Android developer preview | Local device paths, traffic and quality, optional private reporting and ICMP checks. [Android 10 field tests](test/android/FULL-24F.md) cover a temporary network session and two-way Taildrop transfers. |
| [Embedded](docs/PHASE3B-EMBEDDED.md) | Existing Mihomo integration. FlClash work is paused | Observations and bounded probes from the configured Tailscale outbound |

On a fresh installation, [Windows Desktop](desktop/README.md), [Linux Full](deploy/full/README.md) and [Android Full](docs/ANDROID-FULL.md) can enroll with a Tailscale Auth Key. Lite uses the existing VPN. Device enrollment and permission to submit monitoring data are separate.

Each collector sees only the peers available to it. Two observers can describe the same connection. Their byte counts are kept separate to avoid double counting.

## Development

The root module requires Go `1.26.1+`. To match CI, use `1.26.12`. The private runtime and image build pin Go `1.27.5` and use Node.js 24 with npm. Run these checks from the repository root. The race detector requires a supported C toolchain.

```sh
go vet ./...
go test ./...
go test -race ./...
npm --prefix web ci --ignore-scripts --no-audit
npm --prefix web test
npm --prefix web run build
```

- **Build and test** · [Architecture](docs/ARCHITECTURE.md) · [Protocol](docs/PROTOCOL.md) · [Testing](docs/TESTING.md) · [CI](docs/CI.md)
- **Operations** · [Deployment options](docs/DEPLOYMENT.md) · [Private dashboard](docs/PRIVATE-RUNTIME.md) · [Alert center](docs/ALERTS.md) · [DERP design](docs/DERP.md)
- **Plan and release** · [Product requirements](PRD.md) · [Roadmap](docs/ROADMAP.md) · [Decisions](docs/adr/README.md) · [Versioning](docs/VERSIONING.md) · [Release process](docs/RELEASING.md)
- **Contribute** · [Pull request guide](CONTRIBUTING.md) · [Repository rules](AGENTS.md) · [Docs guide](docs/DOCS.md) · [Report a bug](https://github.com/molicherry/Tailnet-Observer/issues) · [Security policy](SECURITY.md)

For a bug report, include the platform, build revision, collector mode and steps to reproduce. Remove node identifiers, pairing lines and credentials. Report vulnerabilities privately using the [security policy](SECURITY.md).

## License

Tailnet Observer’s original code and documentation, including the SDK, are available under the [MIT License](LICENSE). Keep the copyright and permission notices with copies or substantial portions of the software.

Third-party components and upstream code in patches retain their own licenses. See [NOTICE](NOTICE) and the [distribution guide](docs/UPSTREAM.md).
