[English](README.en.md) | [简体中文](README.md) · [Project home](../../README.md)

# Deploy Tailnet Observer with Docker Compose

The default stack uses **two images, Server and DERP**. It runs five containers with one sign-in on `core`. Server and the relay share Full’s network identity and keep their application state separate. `manager` and `runner` use only local sockets. Server includes the dashboard. No container publishes a host port.

> **Development preview** · First-time pairing also requires a trusted **Windows x64** device on the same tailnet. It becomes the dashboard reader. If no images have been published for your revision, [build locally](#build-locally). Pushing code does not publish images.

[Get images](#get-images) · [Combined deployment](#combined-deployment) · [Pair the reader](#pair-the-windows-reader) · [Dashboard](#open-the-dashboard) · [Troubleshooting](#troubleshooting) · [Upgrades](#upgrade-and-roll-back)

## Choose a deployment

| Goal | Compose file | What runs |
| --- | --- | --- |
| [Deploy VPN, dashboard and private relay](#combined-deployment) | [compose.yml](compose.yml) | Enable local collection in Settings and submit relay requests as a dashboard administrator |
| [Run just the receiver](#standalone-server) | [compose.server.yml](compose.server.yml) | `server` joins as its own device without TUN or a host VPN |
| [Add a Full node to an existing receiver](#add-a-full-collector) | [compose.full.yml](compose.full.yml) | A new VPN node and a `collector` that reports to another Server |
| [Observe an existing Tailscale container](#add-a-lite-collector) | [compose.lite.yml](compose.lite.yml) | `lite` shares the selected container’s network and LocalAPI directory volume |

The container VPN serves only that project. The [Linux Full development ZIP](../full/README.md) has its own amd64-only instructions. For a host-wide VPN or to reuse a physical host's existing Tailscale identity, choose [native Linux installation](../../docs/SYSTEMD.md). Keep the host VPN state, host network and Docker socket out of these containers. `compose.example.yml` is an architecture example only.

## Before you begin

- Use Docker Engine and Compose v2 on Linux amd64 or arm64. The combined setup needs `/dev/net/tun`, `NET_ADMIN`, `NET_RAW` and support for `pid: service:core`. Only the core receives the device and capabilities.
- Use Git and a trusted checkout containing the chosen Compose file. Run the shell blocks in order from the repository root in the same private terminal. Check the Docker context, use a new project name and fresh volumes, and stop on errors.
- Connect the Windows reader to official Tailscale. Its node and any intended writers need access to the receiver’s tailnet IPv4 on TCP `8080`. Keep host ports unpublished. This walkthrough uses private HTTP. Prepare [optional HTTPS](../../docs/PRIVATE-RUNTIME.md) before pairing if required.
- Keep sign-in links, pairing lines and credentials out of logs, issues, environment files and CI. Use interactive terminals without recording. Leave implicit sign-in variables such as `TS_AUTHKEY` unset.

For a fresh checkout, replace `COMMIT_SHA` with the 40-character ID of a trusted commit that includes these Compose files. Skip this block if you already have that checkout.

```sh
git clone --no-checkout https://github.com/molicherry/Tailnet-Observer.git
cd Tailnet-Observer
git switch --detach COMMIT_SHA
```

In the repository root, confirm the revision and Docker target before continuing.

```sh
docker compose version
docker context show
git rev-parse HEAD
```

## Get images

Choose **one** source below. Both paths set the shell variable `images`. Development builds are intended for isolated evaluation. For production, independently verify the release public key, manifest signature and `IMAGES.json` digest, then check the platform test results. If you start a new terminal later, restore that variable, the project settings and the Compose function.

### Use GHCR images

1. Find a successful [GHCR development images workflow](../../.github/workflows/ghcr.yml) for the revision you intend to deploy. Download `ghcr-<40-character-commit>-<run-attempt>` and put its `images.env` and `IMAGES.json` in `build/ghcr/`. Check the run, commit and matching Compose files.
2. Compare both `ghcr.io/molicherry/tailnet-observer/...@sha256:...` entries with the multi-platform **index** digests in `IMAGES.json`. Private packages require read access. Use your Docker credential store. There is no `latest` tag.
3. Run these commands, then skip to [the Windows reader](#prepare-the-windows-reader). If the artifact is unavailable, follow the local build below.

```sh
images=./build/ghcr/images.env
test -r "$images"
```

### Build locally

Use Git, Go **1.27.5**, Node.js **24**, npm and Docker Buildx. The first build needs access to Go modules, npm, base images and Debian packages. Start in a clean checkout where `build/image-input` and `build/local-images.env` do not yet exist.

```sh
npm --prefix web ci --ignore-scripts --no-audit
npm --prefix web run build
go run -mod=readonly ./scripts/build-linux-full -docker-dir image-input
```

This applies the pinned upstream patches, checks static Linux binaries for both architectures and prepares a context containing only the expected binaries, checksums and licenses. The following commands [build and load](https://docs.docker.com/reference/cli/docker/buildx/build/) two images for the local architecture only. They do not publish anything. Never use the repository root as the Docker context.

```sh
(
  set -euC
  case "$(uname -m)" in
    x86_64) platform=linux/amd64 ;;
    aarch64|arm64) platform=linux/arm64 ;;
    *) exit 1 ;;
  esac
  revision=$(git rev-parse --short=12 HEAD)
  tag="local-$revision"
  observer_build_image() {
    docker buildx build --load --platform "$platform" \
      --file deploy/docker/Dockerfile --target "$1" \
      --tag "tailnet-observer/$2:$tag" build/image-input
  }
  observer_build_image server observer-server
  observer_build_image derp observer-derp
  cat > ./build/local-images.env <<EOF
OBSERVER_SERVER_IMAGE=tailnet-observer/observer-server:$tag
OBSERVER_DERP_IMAGE=tailnet-observer/observer-derp:$tag
EOF
)
images=./build/local-images.env
```

### Prepare the Windows reader

Use a trusted `observer-lite.exe` from the same build, or cross-compile it from the matching checkout on Linux. This needs Go 1.27.5, GNU `sha256sum` and an unused output path.

```sh
(
  set -eu
  mkdir -p build
  test ! -e build/observer-lite.exe
  cd integrations/tsnetserver
  CGO_ENABLED=0 GOOS=windows GOARCH=amd64 GOAMD64=v1 \
    go build -mod=readonly -trimpath -buildvcs=false -tags=ts_omit_logtail \
    -ldflags='-s -w' -o ../../build/observer-lite.exe .
  sha256sum ../../build/observer-lite.exe
)
```

Transfer the executable to a private local directory on Windows over a trusted channel. Run the following there in PowerShell as your regular user. Compare the hashes before continuing. Keep this window for pairing. Leave any existing paired directory in place.

```powershell
Get-FileHash -Algorithm SHA256 .\observer-lite.exe
```

## Select and check the configuration

Define this function in the Linux terminal. It uses `images`, `project` and `stack` from the current shell. The function clears inherited image variables only in its subshell. Otherwise, [Compose would give shell values precedence](https://docs.docker.com/compose/how-tos/environment-variables/variable-interpolation/) over the selected file. Choose one of the two deployments below.

```sh
observer_compose() (
  set -eu
  unset OBSERVER_SERVER_IMAGE OBSERVER_DERP_IMAGE
  docker compose --env-file "$images" -p "$project" -f "$stack" "$@"
)
```

### Combined deployment

```sh
test -c /dev/net/tun
project=observer-combined
stack=deploy/docker/compose.yml
observer_compose config --images
```

Check that the TUN test succeeds and only the expected `observer-derp` and `observer-server` images appear. For **GHCR** images, run the pull command below. Skip it for a local build.

```sh
observer_compose pull
```

Start the core, follow the sign-in prompt and select the same tailnet as the reader. The last command should return the container node’s private IPv4 address. For key enrollment on a fresh core, replace only the second command with `observer_compose exec core tailnet-observer login-key`. Enter the dedicated Tailscale Auth Key at the hidden prompt. Keep the terminal interactive and secrets out of commands, environment variables and files.

```sh
observer_compose up -d --pull never core
observer_compose exec core tailscale up
observer_compose exec core tailscale ip -4
```

On first setup, leave the following command running at the Windows request prompt. Continue to [pair the reader](#pair-the-windows-reader). Here `host` refers to Full Core inside the Compose project. Previously paired installations can [start the server](#start-the-server) directly.

```sh
observer_compose run --rm --pull never server \
  server-init /var/lib/observer-server --mode host
```

### Standalone Server

Use this route only for a dedicated node. It needs just the `observer-server` image. Skip the core commands above.

```sh
project=observer-server
stack=deploy/docker/compose.server.yml
observer_compose config --images
```

Verify the image. For GHCR run `observer_compose pull`. For first setup run the command below, then pair the reader. Previously paired installations can [start the server](#start-the-server) directly. For a new standalone node you can append `--auth-key` and enter a fresh node key at the hidden prompt. This option is for first-time standalone enrollment.

```sh
observer_compose run --rm --pull never server \
  server-init /var/lib/observer-server --mode standalone
```

## Pair the Windows reader

Leave `server-init` running in the foreground on Linux. Use interactive terminals without `-T` or input/output redirection. In the Windows PowerShell window, run the commands below. Let the program create its own local directory. If that directory is already paired, follow the [rebind instructions](../../docs/SERVER-MODES.md#4-保持原客户端目录并更换接收端) first.

```powershell
$dir = Join-Path $env:LOCALAPPDATA 'TailnetObserverLite'
.\observer-lite.exe lite-init $dir
```

| Step | Action |
| --- | --- |
| 1 | Windows → Linux. Paste the entire `TOP1W.` line |
| 2 | Standalone mode prompts for approval on the same tailnet or for the node key. In the default stack, Server and the relay share Full’s identity |
| 3 | Linux → Windows. Paste the entire `TOP1L.` line, including the checksum after the space |
| 4 | Windows → Linux. Paste the entire `TOP1OK.` line. Wait for both terminals to confirm success |

Each side allows 20 minutes for first pairing, including up to 10 minutes for sign-in. If interrupted, [check the existing state](../../docs/PRIVATE-RUNTIME.md#双终端首次绑定) before retrying. Keep the volumes intact.

## Start the server

In the original Linux terminal, look for `selected=host` in the combined deployment or `selected=standalone` for a separate node. Check for `pending=none` and `failed=none`.

```sh
observer_compose up -d --pull never
observer_compose ps
observer_compose exec server observer-server server-mode /var/lib/observer-server status
```
**Default combined stack only.** The relay uses the running Full node. Allow two pull cycles (about 20 seconds). Check that `primary` reports `running` and both `seen` and `checked` advance.

```sh
observer_compose exec manager observer-derp-manager status
```

For a previously enrolled independent relay, keep the project name and volumes, select [compose.independent.yml](compose.independent.yml) instead of the default file and verify the binding. Never swap state directories across modes. A [second host](../../docs/PRIVATE-DERP.md#manage-a-second-relay) needs only one relay node.

Deploying a relay does not redirect traffic. To use it for a specific Full connection, [configure both endpoints](../../docs/PRIVATE-PATH.md). Compare measurements and verify that packet counters increase on the selected relay.

The relay accepts TCP 33433 only at its verified tailnet address. Limit network access to the intended test devices. The manager has no network port. Keep public ports, tunnels and external STUN disabled. Leave the official DERP map unchanged. See the [private relay guide](../../docs/PRIVATE-DERP.md) for dashboard operations.

In the Windows pairing terminal, check the credentials and leave the collector running in the foreground. If you open a new terminal, set `$dir` to the directory used during pairing.

```powershell
.\observer-lite.exe lite-check $dir
if ($LASTEXITCODE -eq 0) { .\observer-lite.exe lite-run $dir }
```

## Open the dashboard

Once you see `Lite snapshot acknowledged`, open a second PowerShell window as the same user in the same program directory. Make sure your browser connects directly to the private address. A proxy can change the identity the server sees.

```powershell
$dir = Join-Path $env:LOCALAPPDATA 'TailnetObserverLite'
.\observer-lite.exe lite-status $dir
$url = .\observer-lite.exe lite-web $dir
if ($LASTEXITCODE -eq 0 -and $url) { Start-Process -FilePath $url }
```

To create the first account, use the **32-character hexadecimal fingerprint** on the page you just opened. Replace `BROWSER_FINGERPRINT` below and run the command on Linux. The container already uses the service account. Leave that account in place.

```sh
observer_compose exec server observer-server \
  web-approve /var/lib/observer-server BROWSER_FINGERPRINT
```

1. Return to the same browser and create the administrator account. Browser requests and approvals expire. Restarting Server ends active sessions.
2. Check **Overview**. Run `.\observer-lite.exe lite-status $dir` again after a reporting interval and verify that both the sample and receipt times advance. The default interval is 30 seconds.
3. For the **combined deployment**, choose Full under **Settings → Collect on this receiver** and confirm with the administrator password. Wait for two consecutive samples before checking traffic. Do not start a separate collector that reports to its own node. For standalone Server, add devices under **Collectors**.

## Add devices to an existing receiver

Run either of these deployments on **another node**. Use a separate project and terminal. Prepare matching images, set `images` again and define the [Compose function](#select-and-check-the-configuration). Under **Collectors → Add collector**, check the receiver address, node ID and tailnet ID before substituting them for the placeholders below. Each additional collector receives write access only.

### Add a Full collector

```sh
project=observer-full
stack=deploy/docker/compose.full.yml
observer_compose --profile monitor config --images
```

Verify that both `core` and `collector` use `observer-server`. For GHCR, run `observer_compose --profile monitor pull`. Start the core and sign in on the same tailnet.

```sh
observer_compose up -d --pull never core
observer_compose exec core tailscale up
observer_compose exec core tailscale ip -4
```

Use the **new Full node’s** stable ID for `COLLECTOR_NODE_ID`. You can look it up in **Nodes** if a collector already sees that device. Check the local identity, interface and core before enrollment.

```sh
observer_compose --profile monitor run --rm --pull never collector \
  full-inspect COLLECTOR_NODE_ID TAILNET_ID
```

If the local check passes, send the request to the **receiver**, using its own `SERVER_NODE_ID`.

```sh
observer_compose --profile monitor run --rm --pull never collector \
  full-join /var/lib/observer-writer/profile SERVER_IP SERVER_NODE_ID TAILNET_ID
```

Check the request ID, node and mode on the dashboard and approve within 10 minutes. Start the collector and verify its first report. To stop collection while keeping the VPN running, use `observer_compose --profile monitor stop collector`.

```sh
observer_compose --profile monitor up -d --pull never collector
observer_compose --profile monitor ps
```

### Add a Lite collector

The existing Tailscale container must be running in kernel mode with a `tailscale0` interface. Set the container name and the **named volume** it mounts at `/run/tailscale`. Verify that UID 10003 can issue the required read-only LocalAPI requests. A read-only mount alone cannot restrict which methods a socket accepts.

```sh
project=observer-lite
stack=deploy/docker/compose.lite.yml
export TAILSCALE_CONTAINER=EXISTING_CONTAINER
export TAILSCALE_API_VOLUME=EXISTING_SOCKET_VOLUME
observer_compose config --images
```

Check for `observer-server`. For GHCR, run `observer_compose pull`. Then submit the request.

```sh
observer_compose run --rm --pull never lite \
  lite-join /var/lib/observer-lite SERVER_IP SERVER_NODE_ID TAILNET_ID
```

Review and approve the request. Start Lite and check that report times advance.

```sh
observer_compose up -d --pull never lite
observer_compose ps
```

## Troubleshooting

| Symptom | First checks |
| --- | --- |
| Image unavailable or missing variables | Check the workflow result, package read access, the `images` path and `config --images` output. Build locally if no images are available |
| `core` fails to start or has no private address | Check Linux TUN support, core capabilities, sign-in and device approval. Standalone Server can run without TUN |
| Pairing requires a trusted terminal | Run `docker compose run --rm` in a private terminal with a TTY. Avoid pipelines and background jobs |
| Host identity verification fails | Check `core` is online. Use the matching Compose file with shared network, PID namespace and LocalAPI directory. Keep `init: true`. Leave privileged mode disabled |
| `peer rejected` or dashboard unreachable | Run `lite-web` on the paired Windows device. Check tailnet policy and browser proxy settings. Avoid `localhost:8080`, public IPs and port forwarding |
| Browser approval fails | Confirm the project, mode and running server. Use the current page’s fingerprint and the default container user. If you already have an account, sign in directly |
| Devices appear without byte or packet counts | Lite has no traffic counters. Check Full authorization, consecutive reports and the mixed-link filter under **Traffic by purpose** |
| Relay is unavailable | Check that `core` is online, `derp` can verify its identity, and `manager` and `runner` are running. In independent mode, also check the relay enrollment. Server can continue monitoring. |

### Monitoring storage (development)

A private administrator can open **Settings → Monitoring storage** to check the database, WAL files and pending pages. Optional Compose variables on the `server` service take effect when you recreate the receiver container. Set `OBSERVER_SERVER_DB_MIB` to a logical database limit of 64 to 1048576 MiB or `OBSERVER_SERVER_WAL_MIB` to a pending-page threshold of 8 to 4096 MiB. Use positive decimal integers without leading zeros. Both are unset by default. The receiver refuses a limit smaller than the existing database. The WAL threshold pauses new batches until checkpoints catch up. The log file can grow beyond the threshold. Check long-running reads before intervening and leave the WAL in place. Reserve separate space for credentials, backups and temporary files.

## Upgrade and roll back

| Volume | Contents | Owner |
| --- | --- | --- |
| `server-state` | Receiver identity, pairing, permissions, accounts and history | UID 10002 |
| `vpn-state` | Containerized Full’s VPN identity | root, `core` only |
| `writer-state` / `lite-state` | Configuration and queued reports for remote receivers | UID 10001 / 10003 respectively |
| `local-api` | Socket directory. The Lite project uses an external volume | Managed by the corresponding VPN core |
| `derp-state` | Network binding and rollback journal. Includes a VPN identity only for independent enrollment | UID 10006 |
| `manager-state` | Decisions and status | UID 10004 |
| `manager-ipc` / `relay-ipc` | Socket directories only. Do not restore them as identities | UIDs 10004 / 10006 |

Keep each private state directory owned by its service account with mode `0700`. The socket directory is separate.

1. Resolve pending relay trials, rollback or reconciliation first. Record the previous revision, image references, Compose file and project name. Pause writes and stop the relevant services. Take a consistent backup of persistent state with ownership and permissions intact. `observer_compose stop` also stops the combined node’s VPN. For a Full collector project use `observer_compose --profile monitor stop`. Keep an independent management channel available. Never use `down -v` to clean up.
2. Check the new digests and the target project. Use the same version of Core and Server. When recreating the core, recreate the services sharing its namespaces. Skip `server-init` on paired installations.
3. Verify the receiver identity, dashboard access, original history and two consecutive reports. On failure, stop the new instances and restore the previous programs and matching state backup together. Never run two copies of the same identity at once.
4. To **change receiver identity**, follow [switching and rebinding](../../docs/SERVER-MODES.md). History, accounts and queues remain separate. Switching back restores access to the original history.

## GitHub Container Registry development images

Maintainer notes follow [PRD](../../PRD.md) section 11.3, D02, D04, D06, D10, T27, T40, T55–T57 and A05, [ADR-0063](../../docs/adr/0063-container-platforms.md) and [ADR-0072](../../docs/adr/0072-local-collection-and-rebind.md).

- Once the latest push CI for the current protected `main` commit passes, maintainers can manually run **GHCR development images**. Restrict the `ghcr-development` environment to protected main and consider independent approval. Check [GHCR permissions](https://docs.github.com/en/packages/working-with-a-github-packages-registry/working-with-the-container-registry). Only the publishing job needs package write access.
- `observer-server` and `observer-derp` each have one Linux amd64 and arm64 index at `ghcr.io/molicherry/tailnet-observer/<image>:sha-<40-character-commit>`. Separate Full and Lite projects use the Server image with different commands, users and state directories. No Docker Hub mirror is maintained.
- The shared build stage copies the [project license](../../LICENSE), [attributions](../../NOTICE) and bundled third-party licenses to `/usr/share/doc/tailnet-observer/licenses/` in both images. Before building, CI checks that `LICENSE` and `NOTICE` match the source revision byte for byte.
- The build and publish jobs check the main CI results and OCI layouts. [Skopeo](https://github.com/containers/skopeo/blob/main/docs/skopeo-copy.1.md) preserves the multi-platform digests during transfer. The workflow checks each result in GHCR. Reuse a tag only for an identical digest. The two pushes are independent. After a partial failure, retry the failed job with the original artifacts and keep existing tags intact.
- Git tags do not trigger development images. Release candidates also require signatures, licenses, corresponding sources, bills of materials and on-device tests. The DERP image includes the Manager CLI. See the [release matrix](../../docs/RELEASING.md#docker-怎么计数).

### CI image verification

Each architecture has eight program inventories. The Runner currently links only the main module and the Go standard library. From a trusted checkout, CI and GHCR use `phase3-bom -runner-rebuild "$arch"` to check its dependency graph offline and reproduce the binary byte for byte. Verification repeats the build. The generic mode still rejects empty module tables. These development inventories cover only part of the release checks. Review licensing and signatures separately. See [ADR-0109](../../docs/adr/0109-runner-build-inventory.md).

The [Linux workflow](../../.github/workflows/ci.yml) uses a dual-platform Buildx builder, GNU tar and Compose v2 on an isolated runner. Start with the context prepared by the first step under [Build locally](#build-locally). The example namespace below is intentionally unresolvable. These commands export and read back [OCI layouts](https://docs.docker.com/build/exporters/oci-docker/).

```sh
node scripts/ci/docker.mjs build image-input image-output registry.example.invalid/observer v0.0.0-beta.1
node scripts/ci/docker.mjs verify image-input image-output registry.example.invalid/observer v0.0.0-beta.1
```

`build` checks the input allowlist and generates two multi-platform indexes in a new `build/image-output/` directory. No images are loaded or pushed. `verify` checks indexes, platform manifests, configuration, layer digests, users, entrypoints and binary contents. CI also verifies six Compose configurations and sixteen program SBOMs. `IMAGES.json` uses the `observer-images-v1` schema and records the namespace, tag, index digests and separate per-platform digests. Follow [candidate verification](../../docs/CI.md#本地核验候选制品) on the actual artifacts before release.
