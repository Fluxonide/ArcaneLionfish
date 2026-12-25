FROM golang:1.26-bookworm AS builder
RUN apt-get update && apt-get install -y --no-install-recommends libvips-tools && rm -r /var/lib/apt/lists/*
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY cmd/ ./cmd/
COPY internal/ ./internal/
RUN go test ./... && go build -trimpath -ldflags="-s -w" -o /bot ./cmd/bot

FROM debian:bookworm-slim
RUN apt-get update && apt-get install -y --no-install-recommends libvips-tools && rm -r /var/lib/apt/lists/*
COPY --from=builder /etc/ssl/certs/ca-certificates.crt /etc/ssl/certs/
WORKDIR /app
RUN mkdir data && chown 10001:10001 data
COPY --from=builder /bot /app/bot
ENV GOMEMLIMIT=256MiB GOMAXPROCS=1 PORT=10000
USER 10001:10001
EXPOSE 10000
ENTRYPOINT ["/app/bot"]
