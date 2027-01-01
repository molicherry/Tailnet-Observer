[English](COMPATIBILITY.md) | [简体中文](docs/zh-CN/COMPATIBILITY.md)

# Compatibility

**Observer `25h` is a development candidate.** Use the [upgrade guide](UPGRADE.md) before changing a working VPN. Build checks, isolated tests and earlier field results cover different risks. This matrix describes the source tree. A release must supply its own signed inventory, test evidence and known limitations.

## Choose a component

| Goal | Component and platform | What to check first |
| --- | --- | --- |
| Monitor an existing network | [Server](docs/SYSTEMD.md) on Linux amd64 or arm64 | A healthy system VPN can supply the receiver identity. Standalone mode joins as another node. Only the amd64 native kit includes the optional local Full installer. |
| Keep the existing VPN client | [Lite](docs/PRIVATE-RUNTIME.md) on Windows x64 or Linux | Lite reads the installed client. Core-only counters and private path selection require Full. |
| Run one desktop VPN | [Windows Full](desktop/README.md) on Windows 10 or 11 x64 | Use the complete installer. The setup wizard distinguishes a clean host, a stock client and a managed Full installation. The ARM64 build check does not qualify an ARM64 installer. |
| Run Full on Windows Server | [Server preflight](docs/adr/0046-windows-server-full.md) on x64 Desktop Experience, 2022 (20348) or 2025 (26100) | Standalone or member servers only. Exclude Server Core and domain controllers. Earlier [Server 2025 checks](test/phase3c/PRESERVE-SERVER-2026-12-20.md) do not validate this candidate or Server 2022. |
| Run Full on Linux | [Native kit](deploy/full/README.md) on x86_64 with systemd and TUN | Check recovery access before migration. The native installer and the two container architectures have separate acceptance criteria. |
| Prepare Full on an ARM64 appliance | [BusyBox offline kit](deploy/full/busybox/README.md) for Linux arm64 | Install and verify the programs without changing the running VPN, startup scripts or reporting. |
| Take over an existing BusyBox VPN | [Managed ARM64 kit](deploy/full/busybox/BUSYBOX.md) (private development build) | On the reviewed rcS/rcK and S98tailscale layout, `plan --preserve` checks whether the [verified 1.106.4 pair](docs/adr/0137-busybox-preserve-1064.md) or a matching 1.106.6 build can keep the node. Trial and rollback require an independent console. [One Linux 4.4 device](test/phase3a/BUSYBOX-MONITOR-2026-12-31.md) retained its node and addresses and reported through the unprivileged collector. Boot hooks were checked. A physical reboot remains untested. |
| Run Full on a phone | [Standalone Android Full](docs/ANDROID-FULL.md), arm64-v8a, minimum API `26`, target API `34` | Development package `org.tailnetobserver.full.dev`. [Earlier phone tests](test/android/FULL-24F.md) are separate from current APK readback. [CI builds an unsigned APK](docs/adr/0113-android-ci-review.md) for inspection only. Embedded FlClash work is paused. |
| Deploy with containers | [Compose](deploy/docker/README.en.md) for Linux amd64 and arm64 | Two image targets, Server and private DERP. The combined stack shares one VPN identity. Check the OCI index and platform digest before rollout. A cross-build alone does not validate a running image. |
| Use a private relay | [Observer DERP](docs/PRIVATE-DERP.md) inside the same tailnet | Requires existing connectivity to the relay. [Manual and automatic path selection](docs/PRIVATE-PATH.md) require consent and compatible Full code at both ends. Disabled by default. |

**Control plane.** This preview targets official Tailscale and one tailnet per deployment. Headscale is planned for P1. A relay on the private network cannot bootstrap a disconnected tailnet. Server can request a change, while Manager authorizes it separately.

## Check the versions

The Observer build, upstream core and telemetry profile have separate version numbers. A matching core version does not prove that two builds contain the same patches. Check the [patch list and dependency sources](docs/UPSTREAM.md) and the actual artifact manifests.

| Full client | Tailscale source | Pinned commit | Writer profile |
| --- | --- | --- | --- |
| Linux | `v1.106.6` | `bd219a1824803eebe7d61aa7454d94c684f2d22d` | `full-linux-2` |
| Windows | `v1.106.6` | `bd219a1824803eebe7d61aa7454d94c684f2d22d` | `full-windows-1` |
| Android | `v1.106.6` | `bd219a1824803eebe7d61aa7454d94c684f2d22d` | `full-android-2` |

- **Receiver first.** Update the receiver before deploying a Linux or Android Full client with a newer profile. Older `full-1` Linux clients and `full-android-1` phones remain readable on their original `v1.106.4` core (`495fc46e0376ace00c2c941cafd9d43a7be01e73`). Keep the original profile and revision on every record.
- **Data.** Telemetry schema `1`, receiver history schema `5`. The latter applies only to the history database. Accounts, grants, relay usage and Manager state have separate stores. See [versioning](docs/VERSIONING.md) and the [protocol](docs/PROTOCOL.md).
- **Mixed versions.** A client version needs a private report. A server version needs a verified private acknowledgement. Queue status is optional. A clock estimate requires a later report to complete an exchange. Missing values mean unknown. A stale collector alone cannot establish a VPN outage.
- **Build and test.** Use Go `1.27.5` for the new runtime builds. See [CI](docs/CI.md), [Phase 3 evidence](docs/PHASE3-EXIT-REVIEW.md) and [release checks](docs/RELEASING.md). Full installer signing, physical-device tests, image verification and public distribution each need their own evidence.

Scope follows [PRD](PRD.md) D02, D03, D06, D10, T30, T36, T40, T55–T57, T64, T67 and AT28.
