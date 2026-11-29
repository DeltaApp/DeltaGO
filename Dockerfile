# syntax=docker/dockerfile:1

ARG GO_VERSION=1.26

################################################################################
# Build a static binary.
FROM golang:${GO_VERSION}-alpine AS build
WORKDIR /src
# Let Go fetch the toolchain a newer go.mod asks for instead of failing.
ENV GOTOOLCHAIN=auto

# Download dependencies first so they are cached between source changes.
COPY go.mod go.sum ./
RUN --mount=type=cache,target=/go/pkg/mod go mod download

ARG VERSION=dev
COPY . .
RUN --mount=type=cache,target=/go/pkg/mod \
    --mount=type=cache,target=/root/.cache/go-build \
    CGO_ENABLED=0 go build -trimpath -ldflags="-s -w -X main.version=${VERSION}" -o /out/server main.go

################################################################################
# Minimal runtime image, running as a non-root user.
FROM alpine:3.20 AS final

# CA certificates are needed to call the GIF provider over HTTPS.
RUN apk add --no-cache ca-certificates \
 && adduser -D -u 10001 delta

WORKDIR /app
COPY --from=build /out/server ./server
COPY --from=build /src/public ./public

USER delta
EXPOSE 7831

HEALTHCHECK --interval=30s --timeout=5s --start-period=10s --retries=3 \
  CMD wget -qO- "http://127.0.0.1:${PORT:-7831}/healthz" >/dev/null || exit 1

ENTRYPOINT ["./server"]
