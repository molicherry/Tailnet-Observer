# Build only from the extracted, verified Linux amd64 development kit.
FROM debian:bookworm-slim AS base
RUN apt-get update && apt-get install -y --no-install-recommends ca-certificates \
    && apt-get clean && find /var/lib/apt/lists -type f -delete
COPY licenses/ /usr/share/doc/observer-full/licenses/
COPY BUILD.txt README.md /usr/share/doc/observer-full/

FROM base AS core
RUN apt-get update && apt-get install -y --no-install-recommends iproute2 iptables \
    && apt-get clean && find /var/lib/apt/lists -type f -delete \
    && install -d -m 0700 /var/lib/observer-tailscaled \
    && install -d -m 0755 /run/tailscale
COPY --chmod=0755 bin/tailscaled bin/tailscale /usr/local/bin/
ENTRYPOINT ["/usr/local/bin/tailscaled"]
CMD ["--tun=tailscale0","--statedir=/var/lib/observer-tailscaled","--socket=/run/tailscale/tailscaled.sock","--port=0"]

FROM base AS collector
RUN groupadd --gid 10001 observer-full \
    && useradd --uid 10001 --gid 10001 --no-create-home --shell /usr/sbin/nologin observer-full \
    && install -d -o 10001 -g 10001 -m 0700 /var/lib/observer-writer
COPY --chmod=0755 bin/observer-agent-full /usr/local/bin/
USER 10001:10001
ENTRYPOINT ["/usr/local/bin/observer-agent-full"]
CMD ["full-run","/var/lib/observer-writer/profile"]
