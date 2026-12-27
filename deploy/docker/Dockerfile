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

# The two products use separate UIDs and independent saved state per
# process. Pre-create socket volume roots with identical ownership on
# both sides so either side can be the first container created.
FROM common AS server
RUN apt-get update && apt-get install -y --no-install-recommends iproute2 iptables \
    && apt-get clean && find /var/lib/apt/lists -type f -delete \
    && install -d -m 0700 /var/lib/observer-tailscaled \
    && install -d -m 0755 /run/tailscale \
    && install -d -o 10001 -g 10001 -m 0700 /var/lib/observer-writer \
    && install -d -o 10002 -g 10002 -m 0700 /var/lib/observer-server \
    && install -d -o 10003 -g 10003 -m 0700 /var/lib/observer-lite \
    && install -d -o 10004 -g 10004 -m 0711 /run/observer-manager
COPY --from=checked --chmod=0755 /checked/observer-server /checked/observer-agent-full /checked/tailnet-observer /checked/tailscaled /checked/tailscale /usr/local/bin/
USER 10002:10002
ENTRYPOINT ["/usr/local/bin/observer-server"]
CMD ["serve","/var/lib/observer-server"]

FROM common AS derp
RUN install -d -o 10004 -g 10004 -m 0700 /var/lib/observer-manager \
    && install -d -o 10004 -g 10004 -m 0711 /run/observer-manager \
    && install -d -o 10006 -g 10006 -m 0700 /var/lib/observer-derp \
    && install -d -o 10006 -g 10006 -m 0711 /run/observer-relay
COPY --from=checked --chmod=0755 /checked/observer-derp /checked/observer-derp-manager /checked/observer-derp-runner /usr/local/bin/
USER 10006:10006
ENTRYPOINT ["/usr/local/bin/observer-derp"]
CMD ["serve","private","primary","10005"]
