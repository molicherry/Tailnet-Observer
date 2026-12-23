# Build only from the directory produced by build-linux-full -docker-dir.
# The base digest is the multi-platform index, not an amd64 child manifest.
ARG BASE=debian:bookworm-slim@sha256:8fc23199a66929a35c183c2592c022cd5a99f07fd512fc0e1b9cee4b7329fe2c
FROM --platform=$BUILDPLATFORM ${BASE} AS checked
ARG TARGETOS
ARG TARGETARCH
COPY ${TARGETARCH}/ /checked/
WORKDIR /checked
RUN test "$TARGETOS" = linux && (test "$TARGETARCH" = amd64 || test "$TARGETARCH" = arm64) \
    && sha256sum --strict -c SHA256SUMS

FROM ${BASE} AS common
LABEL org.opencontainers.image.source="https://github.com/molicherry/Tailnet-Observer"
RUN apt-get update && apt-get install -y --no-install-recommends ca-certificates \
    && apt-get clean && find /var/lib/apt/lists -type f -delete
COPY licenses/ /usr/share/doc/tailnet-observer/licenses/

FROM common AS server
RUN install -d -o 10002 -g 10002 -m 0700 /var/lib/observer-server
COPY --from=checked --chmod=0755 /checked/observer-server /usr/local/bin/observer-server
USER 10002:10002
ENTRYPOINT ["/usr/local/bin/observer-server"]
CMD ["serve","/var/lib/observer-server"]

FROM common AS lite
RUN install -d -o 10003 -g 10003 -m 0700 /var/lib/observer-lite
# The private runtime supports both lite-run and full-run. Use the socket
# and interface of the explicitly selected existing kernel-mode client.
COPY --from=checked --chmod=0755 /checked/observer-agent-full /usr/local/bin/observer-agent-lite
USER 10003:10003
ENTRYPOINT ["/usr/local/bin/observer-agent-lite"]
CMD ["lite-run","/var/lib/observer-lite"]

FROM common AS core
RUN apt-get update && apt-get install -y --no-install-recommends iproute2 iptables \
    && apt-get clean && find /var/lib/apt/lists -type f -delete \
    && install -d -m 0700 /var/lib/observer-tailscaled \
    && install -d -m 0755 /run/tailscale
COPY --from=checked --chmod=0755 /checked/tailscaled /checked/tailscale /usr/local/bin/
ENTRYPOINT ["/usr/local/bin/tailscaled"]
CMD ["--tun=tailscale0","--statedir=/var/lib/observer-tailscaled","--socket=/run/tailscale/tailscaled.sock","--port=0"]

FROM common AS collector
RUN install -d -o 10001 -g 10001 -m 0700 /var/lib/observer-writer
COPY --from=checked --chmod=0755 /checked/observer-agent-full /usr/local/bin/observer-agent-full
USER 10001:10001
ENTRYPOINT ["/usr/local/bin/observer-agent-full"]
CMD ["full-run","/var/lib/observer-writer/profile"]
