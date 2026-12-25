FROM golang:1.26-bookworm AS builder
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY *.go ./
RUN go test ./... && go build -trimpath -ldflags="-s -w" -o /bot .

FROM debian:bookworm-slim
COPY --from=builder /etc/ssl/certs/ca-certificates.crt /etc/ssl/certs/
WORKDIR /app
RUN mkdir data && chown 10001:10001 data
COPY --from=builder /bot /app/bot
ENV GOMEMLIMIT=256MiB GOMAXPROCS=1 PORT=10000
USER 10001:10001
EXPOSE 10000
ENTRYPOINT ["/app/bot"]
