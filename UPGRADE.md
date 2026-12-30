[English](UPGRADE.md) | [简体中文](docs/zh-CN/UPGRADE.md)

# Upgrade and recovery

Check the [compatibility matrix](COMPATIBILITY.md) for the target build. This guide describes the development workflow. Use an independently verified installer and release manifest for the exact platform and channel. A working preview, a matching file name or a checksum from the same download does not establish release approval.

> **Hold new Windows Full 25c installations.** [Field tests](test/phase4/FULL-PATH-FIELD.md) confirmed two specific switching scenarios. Later checks found [dependency advisories](docs/adr/0106-security-builder-pins.md) and [early failback when different criteria shared a counter](docs/adr/0112-path-failback.md). Leave automatic selection off until the replacement is signed and tested on the target platform. Local reviews of the 25h source tree do not authorize a production rollout.

## Before changing anything

1. Record the current Observer version, installation type, receiver identity, accepted collectors and latest sample times. Keep identifiers and credentials private.
2. Resolve unfinished migrations, recovery operations and relay trials with their original tools. Save the old binaries, manifests, service definitions, complete private state and a tested recovery copy. Preserve ownership and permissions.
3. If the network core can change, arrange a restorable snapshot, a console independent of this VPN and time for an interruption. Finish transfers and save remote sessions. Keep another route to the machine until the checks below pass.

## Update the receiver first

Stay in the existing receiver mode. Preserve the complete state directory, including the mode selection and both identities if present. Check free space and stop writes for a consistent backup. Never copy only a running SQLite database or discard its WAL.

| Deployment | Update | Recovery |
| --- | --- | --- |
| [Native Server](docs/SYSTEMD.md) | Keep the verified service account and configuration. Replace the intended package and matching service files. Restart, check the identity and open the original history. | Stop the new instance. Pair the old binary with a compatible complete backup. The optional `history-backup` covers history alone. `restore-copy` creates a separate verified copy. |
| [Compose](deploy/docker/README.en.md) | Keep the project name, compose files, image digests and persistent volumes. Update the shared core and Server together and recreate services sharing that network namespace. | Use the previous digests with their own state. Never remove the volumes or run two copies with the same identity. |
| [Private DERP](docs/PRIVATE-DERP.md) | Check for a pending trial. Update one site at a time through its separately authorized Manager. Retain its own recovery state. | Verify rollback and a working path at the site before changing another. A Server backup does not recover Manager. |

Do not initialize a paired instance again. A [receiver identity change](docs/SERVER-MODES.md) needs explicit rebinding. Keep accounts, queued samples, approvals and history with their original target. Check the first private acknowledgement and the next reporting interval after applying a binding.

## Pick the client path

| Current installation | Action |
| --- | --- |
| Lite with stock Tailscale | Stop only the collector before updating it. Keep its approved profile, state directory and user. Start it once. |
| Clean Windows x64 | Use the full setup wizard and sign in after installation. The separate development MSI is for clean systems only. |
| Windows with stock Tailscale | Use the wizard’s migration checks. An identity-preserving trial requires a compatible same-machine state. A fresh login may create a different node. Never replace an EXE by hand. |
| Windows with Full | Reopen the signed installer under the usual account. Use maintenance for the detected clean, migrated or independent installation. Preserve the stock software and recovery records wherever the verified migration still depends on them. |
| Linux with stock Tailscale | Follow the [systemd migration guide](deploy/full/MIGRATION.md). The same-device identity-preserving path still needs field qualification. A new login can create a different node. |
| Linux with Full | Use the [signed update trial](deploy/full/README.md#试用升级) only after updating the receiver. Preserve the original installation and evidence. Verify both manifests and use an independent console to check recovery. |
| Standalone Android Full | Use the same package name and signing identity with an increased version code. Check the correct existing account and VPN permission. Do not uninstall or clear data to simulate an upgrade. |

**Guided installation (unreleased).** Follow the recommended action in the [setup window](deploy/full/WINDOWS-MIGRATION.md#图形安装与恢复). If a previous transaction exists, review its progress. You can enable monitoring later. A missing receiver or pending approval does not block VPN installation. The 25h R4 package still uses the previous interface.

**Windows core trials.** The [wizard](deploy/full/WINDOWS-MIGRATION.md) requests a normal desktop exit. A desktop-only update keeps the VPN running. A core switch can interrupt remote access. During the 15-minute trial, verify node identity, expected addresses, DNS, routes and a real application from the original access path before selecting **Keep new version**. An unconfirmed timeout or reboot triggers rollback. If the desktop update fails after core confirmation, repeat desktop maintenance with the same installer. Do not delete earlier rollback folders or uninstall the stock client manually.

**If a Windows update stops.** The [25j trial wizard](docs/adr/0134-windows-update-readiness.md) allows up to a minute while the same verified service keeps reporting startup progress. If it confirms that the previous Full is online, close setup and reopen Tailnet Observer Desktop from Start. No new login is needed. If the result is unknown, keep the installation and backups intact and check recovery before retrying. Use the new installer to get this fix. The existing 25i installer retains its original timeout.

**Background collection on Windows.** [The development service](test/phase3c/BACKGROUND-25H.md) uses a separate local identity. Keep the old collector's profile. If the new desktop offers to continue syncing after you exit, confirming that choice pauses the current sync. For manual handovers and older versions, stop the previous writer first. On the Collectors page, match the pending request to the local comparison, then review the old grant for the same node and mode. Stopping a process keeps its grant active. A receiver with [grant replacement](docs/adr/0131-collector-replacement.md) shows the existing grant beside the request. After verifying both, select **Replace and approve**. Earlier receivers still require separate revocation and approval. Replacement preserves history. Returning to the old writer requires new authorization. Confirm fresh batches after closing the desktop. Changing the server requires a new approval. [Update channels](docs/VERSIONING.md#Windows-Full-更新渠道) require a separately signed feed and explicit local consent.

**Linux Full 22a.** A verified [22a installation](docs/adr/0128-linux-legacy-collector-unit.md) can be a source for an individually signed trial. The installer checks the entire 24-file inventory and both collector units. It restores the previous unit on rollback. Custom units and incomplete targets are unsupported. A Linux host trial is still pending.

**Making a migrated Windows installation independent.** On a supported machine, **Install and remove original** authorizes a second service handoff after you confirm the new Full instance. Remote access can drop again. Have a restorable snapshot and an independent console ready. Leaving removal unchecked keeps the official installation and the original recovery option. In 25h R4, choose between migration alone and migration with removal. For a previously confirmed migration, open [independent installation](deploy/full/WINDOWS-MIGRATION.md#转为独立安装) under **More options** in the new maintenance view. Updating the desktop does not remove the official client.

The wizard checks the original Windows x64 machine-wide package, either the official 1.106.6 standalone MSI or the 1.104.7 EXE with its matching MSI. Before committing the handoff it verifies the node, addresses and network settings. After a successful rollback, it checks the original registration and requests a single start of the previous Full service if stopped and safe to start. Use the independent console if recovery is uncertain. The service keeps the name `Tailscale` after conversion. Check the verified installation type in the wizard to identify the owner.

If Windows has pending file operations (`OWN12`), save your work, restart normally and run the check again. If the check is unavailable (`OWN13`), keep the current installation and check permissions and Windows Update. Leave the system flags in place. An already confirmed migration can continue from maintenance.

## Verify before continuing

- Log in to the same dashboard, open an older interval and confirm that approved collectors produce two successive fresh reports. Check per-peer traffic using known activity. A missing measurement is not zero.
- Check direct connectivity before enabling optional [private relay selection](docs/PRIVATE-PATH.md) on a consenting pair. A delay or loss percentage from route probes describes the probes only.
- If any check fails, stop the rollout. Inspect the original transaction from the independent console and verify which version is actually running. Restore only compatible state. For an Android rollback, rebuild known-compatible code with the same key and a higher version code.

See [release verification](docs/RELEASING.md), [data compatibility](docs/VERSIONING.md) and [PRD](PRD.md) T30, T40, T56, T57, T60, T72 and T80.
