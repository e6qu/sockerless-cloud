# The build images come from mirror.gcr.io, Google's copy of Docker's official
# images, pinned to the index digest Docker Hub serves for the same tag: Docker
# Hub limits anonymous pulls per address, and shared CI runners exhaust it.
FROM mirror.gcr.io/library/golang:1.27.4-alpine@sha256:70bd7ddea8b6cbe5d6943cde279d6b67feb10cc924fb9100d1d8757c1575b280 AS builder
WORKDIR /src
# The context carries the console bundle at simulator-azure/dist, which the
# binary embeds with -tags console: build it first (the build-console action,
# or `make -C simulator-azure embed` after building ui/).
COPY . .
WORKDIR /src/simulator-azure
# The repository go.work lists the sdk/cli/terraform test modules, which
# .dockerignore keeps out of the image context. Replace it with a minimal
# workspace covering just this simulator and its support modules, so the
# build resolves the working tree's sim/ui-auth instead of failing on the
# absent test modules.
RUN --mount=type=cache,target=/go/pkg/mod \
    --mount=type=cache,target=/root/.cache/go-build \
    rm /src/go.work /src/go.work.sum && \
    go work init . ../sim ../ui-auth && \
    CGO_ENABLED=0 go build -tags console -ldflags="-s -w" -o /simulator-azure .

FROM mirror.gcr.io/library/alpine:3.25@sha256:69447917796609cfd4bc55d0e4989e311549510ca3c5ee4eb768e25dce5f78bc
COPY scripts/install-runtime-packages.sh /tmp/install-runtime-packages.sh
COPY scripts/runtime-apks /tmp/runtime-apks
RUN sh /tmp/install-runtime-packages.sh /tmp/runtime-apks \
    && rm -rf /tmp/install-runtime-packages.sh /tmp/runtime-apks
COPY --from=builder /simulator-azure /usr/local/bin/simulator-azure
ENTRYPOINT ["simulator-azure"]
