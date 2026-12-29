# syntax=docker/dockerfile:1
FROM golang:1.26-bookworm AS builder
ARG VERSION=dev
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY assets/ ./assets/
COPY cmd/ ./cmd/
COPY internal/ ./internal/
RUN --mount=type=cache,target=/root/.cache/go-build \
    mkdir /tests && go test -trimpath -c -o /tests/ ./internal/... && \
    go build -trimpath -buildvcs=false -ldflags="-s -w -X goferry/internal/bot.Version=${VERSION}" -o /bot ./cmd/bot

FROM debian:bookworm-slim
RUN apt-get update && apt-get install -y --no-install-recommends libvips-tools && rm -r /var/lib/apt/lists/*
COPY --from=builder /etc/ssl/certs/ca-certificates.crt /etc/ssl/certs/
WORKDIR /app
RUN mkdir data && chown 10001:10001 data
USER 10001:10001
# Exercise the deployed libvips without including test binaries in the image.
RUN --mount=type=bind,from=builder,source=/tests,target=/tests \
    set -e; for suite in /tests/*.test; do "$suite"; done
COPY --from=builder /bot /app/bot
ENV GOMEMLIMIT=256MiB GOMAXPROCS=1 PORT=10000
EXPOSE 10000
ENTRYPOINT ["/app/bot"]
