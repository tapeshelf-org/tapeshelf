# Runs `make ci` on Debian: `make ci-linux`. The sources come as a tar archive on
# the standard input, so nothing is written into the working tree.
#
# The base image is the one of Dockerfile.dev, and the packages are those that
# "Build & Test" in AGENTS.md names.
FROM golang:1.26-trixie@sha256:d4ca7b1da911392371dfaa6475e733b7a6426da36ab8d28ccc7b0899c8191cf9
RUN apt-get update && apt-get install -y --no-install-recommends \
        procps npm python3 zstd sqlite3 \
        libimage-exiftool-perl libvips-tools ffmpeg chromium && \
    rm -rf /var/lib/apt/lists/*

# An ordinary user, as on most machines for CI. LINUX_USER=root runs the tests as
# the user of the production container, for whom no file is closed.
RUN useradd --create-home ci && install -d -o ci /cache /src && \
    git config --system safe.directory /src
USER ci
ENV GOCACHE=/cache/build GOMODCACHE=/cache/mod npm_config_cache=/cache/npm
WORKDIR /src
# `make gen-check` needs a git repository.
ENTRYPOINT ["sh", "-ec", "tar -xf - && git init -q && git add -A && exec \"$@\"", "sh"]
CMD ["make", "ci"]
