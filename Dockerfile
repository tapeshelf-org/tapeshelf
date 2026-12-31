# The production image: tapeshelf, LTFS built from source and the media tools.
# `make image` builds it. "Runtime requirements" in README.md says what the host
# must provide, and compose.yml is an example of how to run it.
#
# LTFS comes before everything that depends on the Go code, so a change there
# does not compile it again. The base images are pinned by digest; packages come
# from the Debian release at build time, so that a rebuild gets security fixes.

FROM debian:stable-slim@sha256:cca278b81870b7181a348383880667206bd348c46de2d4aca3db9eb0ca94f873 AS debian
# LTFS and the media tools need a UTF-8 locale for file names.
ENV LANG=C.UTF-8

FROM debian AS ltfs
RUN apt-get update && apt-get install -y --no-install-recommends \
        autoconf automake gcc icu-devtools libc6-dev libfuse-dev libicu-dev \
        libtool libxml2-dev make pkgconf uuid-dev
# v2.4.9.0-10523. A commit names its exact content, and BuildKit also fetches the
# uthash submodule, which the release archives lack.
#
# Do not move to v2.4.9.1 without reading issue #672 of that project: it sets the
# SP bit in MODE SELECT, which HP LTO-5 drives refuse, and cannot mount a tape.
ADD https://github.com/LinearTapeFileSystem/ltfs.git#efc9e3a5c498504c03c2f1d0b931bae058922104 /src
WORKDIR /src
# No patches. SNMP traps are off because nobody receives them, and the library
# would be one more dependency. Everything else is the upstream default, also the
# missing optimisation (--enable-fast), because that is the build that upstream
# tests.
RUN ./autogen.sh && ./configure --prefix=/usr/local --disable-snmp && make -j"$(nproc)"
# Leaves out what only developers need, and ltfs_ordered_copy, which needs Python.
RUN make install-strip DESTDIR=/out && cd /out/usr/local && \
    rm -rf bin/ltfs_ordered_copy include lib/pkgconfig share && \
    find lib -name '*.la' -delete && find lib -name '*.a' -delete && \
    install -D -m 644 -t share/doc/ltfs /src/LICENSE /src/NOTICES && \
    install -D -m 644 /src/src/libltfs/uthash_submodule/LICENSE share/doc/ltfs/LICENSE.uthash

# Runs on the machine's own platform and cross-compiles.
FROM --platform=$BUILDPLATFORM golang:1.27-alpine@sha256:8a75a689dd0c842764e6df05ff6d8a06fd2c2824f3668352f747bef28e6b39fa AS tapeshelf
WORKDIR /src
COPY go.mod go.sum ./
COPY cmd cmd
COPY internal internal
COPY tools/licences tools/licences
COPY LICENSE /out/doc/
ARG TARGETOS TARGETARCH VERSION
RUN --mount=type=cache,target=/go/pkg/mod \
    --mount=type=cache,target=/root/.cache/go-build \
    go build -o /tmp/licences ./tools/licences && \
    export CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH && \
    go build -trimpath -ldflags="-s -w -X main.version=$VERSION" -o /out/tapeshelf ./cmd/tapeshelf && \
    /tmp/licences "$VERSION" ./cmd/tapeshelf /out/doc

# Demo mode for the internet, see docs/public-demo.md: `docker build --target demo .` builds only
# this and what it needs, without LTFS. It contains one file, so there is no program to start,
# and the user can write only to a volume. `make image` builds the last stage, not this one.
FROM scratch AS demo
COPY --from=tapeshelf /out/tapeshelf /tapeshelf
# Demo mode wants the folder to exist, and leaves it alone.
WORKDIR /data
ENV TAPESHELF_DEMO=1
USER 65534:65534
EXPOSE 8420
CMD ["/tapeshelf"]

FROM debian
RUN apt-get update && apt-get install -y --no-install-recommends \
        ca-certificates tini tzdata \
        libfuse2t64 libicu76 libuuid1 libxml2 \
        ffmpeg libimage-exiftool-perl libvips-tools && \
    rm -rf /var/lib/apt/lists/*
COPY --from=ltfs /out /
# Finds the LTFS libraries, and fails the build when one of their own is missing.
RUN ldconfig && mkltfs --version && ltfsck --version && ltfs --version
COPY --from=tapeshelf /out/tapeshelf /usr/local/bin/tapeshelf
# The licences of what is compiled into it, and where the source is.
COPY --from=tapeshelf /out/doc /usr/local/share/doc/tapeshelf
# tools/imagesources reads from it which source to collect.
ARG VERSION
LABEL org.opencontainers.image.version=$VERSION

# It runs as root: mounting an LTFS tape needs CAP_SYS_ADMIN, which Docker gives
# only to root, the tape devices belong to root, and the files to archive belong
# to anybody. compose.yml takes away the capabilities it does not need.
EXPOSE 8420
HEALTHCHECK --interval=30s --timeout=5s --start-period=30s --start-interval=1s \
    CMD ["tapeshelf", "healthcheck"]
# LTFS moves to the background when it mounts a tape, and somebody must collect
# its exit status: tini does. It passes signals only to tapeshelf, which decides
# when LTFS stops.
ENTRYPOINT ["tini", "--"]
CMD ["tapeshelf"]
