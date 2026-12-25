# ArcaneLionfish

A private Telegram uploader written in Go (`gotd/td` over MTProto) with a single FIFO transfer worker and SQLite state. It forwards Telegram media directly and streams HTTP(S) downloads to temporary disk before uploading the original file.

## Quick Start

Copy `.env.example` to `.env` and fill in your credentials before starting. Keep `./data` and `.env` private, and run only one replica.

### Docker (Prebuilt Linux amd64)

Uses the published GHCR image with `libvips` included (no local compilation or `apt` setup):

```sh
export BOT_IMAGE=ghcr.io/fluxonide/arcanelionfish:v1.0.0-rc.1
docker compose -f compose.release.yaml up -d --pull always
```

Run from the project directory to reuse your `.env` and named `bot-data` volume.

### Native Binary (Linux amd64)

Requires `libvips` on the host (`libvips-tools` on Debian/Ubuntu, `libvips` on Arch) for image previews. Download `arcanelionfish-linux-amd64.tar.gz` and `SHA256SUMS` from a [GitHub Release](https://github.com/Fluxonide/ArcaneLionfish/releases):

```sh
sha256sum -c SHA256SUMS
tar -xzf arcanelionfish-linux-amd64.tar.gz
test -f .env || cp .env.example .env
./arcanelionfish
```

### Build from Source

Requires Go 1.24+, a C compiler (CGO for SQLite), and `libvips`:

```sh
go test ./...
go build -ldflags="-s -w" -o arcanelionfish ./cmd/bot
GOMEMLIMIT=256MiB GOMAXPROCS=1 ./arcanelionfish
```

Or build and run with Docker Compose:

```sh
docker compose up -d --build
```

## Configuration

| Variable | Description |
| --- | --- |
| `API_ID`, `API_HASH` | Telegram API credentials from [my.telegram.org](https://my.telegram.org) |
| `BOT_TOKEN` | Bot token from `@BotFather` |
| `ADMIN_ID` | Admin Telegram user ID |
| `LOG_CHANNEL_ID` | Target channel numeric ID (include `-100` prefix; bot needs post and delete permissions) |
| `ALLOWED_USERS` | Optional comma-separated user IDs; empty allows admin only |
| `PORT` | Optional HTTP readiness server port (`/` and `/health`; Docker defaults to `10000`) |
| `GOMEMLIMIT`, `GOMAXPROCS` | Optional Go runtime limits (`.env` supported for native runs; shell env takes precedence) |

Native runs store settings, counts, and the Telegram session in `./data`. Docker Compose mounts a named volume at `/app/data`.

## Commands & Usage

Send `/start` for the inline menu (**Transfers**, **Settings**, **How to send**). Active transfers share one live-updating progress message with **Source ↗**, **Refresh**, and **Cancel…** buttons.

| Input | Behavior |
| --- | --- |
| HTTP(S) link(s) | Upload each original file with its source link |
| `.txt` document or `/d` / `/dl LIST_URL` | Process all HTTP(S) links found in the list |
| `/s TEXT` or `/send TEXT` | Post an HTML-formatted heading to the channel with link previews disabled (admin) |
| `/s URL [caption]` or `/send URL [caption]` | Publish a file with a formatted caption (admin) |
| Telegram photo, document, or video | Forward the original message where forwarding is permitted |
| `/settings on\|off` | Toggle image previews |
| `/settings en\|zh` | Switch language (English / Chinese) |
| `/stats` | Show queue status and published count |
| `/cancel` | Immediately stop the active job and clear your pending queue |
| `/del FIRST_LINK LAST_LINK` | Delete up to 100 messages inclusively from `LOG_CHANNEL_ID` (admin) |

### Paired Batches

Place `/s` and `/d` commands at the start of lines to post headings before each list downloads. One live progress message tracks all batches and finishes with a combined summary:

```text
/s #album First title

<a href="https://example.org/first">Source</a>
/d https://example.org/first.txt
/s #album Second title

<a href="https://example.org/second">Source</a>
/d https://example.org/second.txt
```

> [!NOTE]
> Hosted lists may contain surrounding text. Image previews always include the source URL even when a custom caption is provided—avoid private or signed URLs you do not want posted.

## Limits & Behavior

- **Queue & Lists**: Up to 32 waiting jobs in memory, 500 items per list, and 256 KiB per list.
- **Transfers**: 1 active file, 2 Telegram upload workers, up to 3 HTTP attempts (45-minute timeout each), and up to 2000 MiB in `TMPDIR` (use disk-backed storage, not tmpfs).
- **Image Previews**: For JPEG, PNG, and WebP, `libvips` generates a separate JPEG (`Q=65`, max `1280×1280`, ≤1,000,000 bytes, stepping down if larger), posts it with the source link, waits 3s, and replies with the untouched original. Falls back to `1024px` or original-only if preview generation or upload fails. `GOMEMLIMIT` excludes the `vips` subprocess.
- **Rate Limits**: Channel posts are spaced ≥3s apart. Flood waits and slow-mode responses pause requests across the main and download connections for the requested duration plus 1s.
- **Progress Updates**: Polled every 5s; **Refresh** triggers an immediate edit (up to once every 2s). Batch transitions and completion update immediately.
- **Hosting**: Render and Railway use the `Dockerfile`. Avoid free tiers that sleep while idle or lack persistent `/app/data` storage.

## Development & Releases

- **Layout**: Entry point in `cmd/bot/main.go`; packages in `internal/{bot,transfer,queue,ratelimit,storage,config}` with co-located tests.
- **Checks**:
  ```sh
  go vet ./...
  go test ./...
  go test -bench Stream -benchtime=1x -benchmem ./internal/transfer
  ```
- **Local release archive** (Linux amd64): `make dist` outputs `arcanelionfish-linux-amd64.tar.gz` and `SHA256SUMS` to `dist/`.
- **CI Releases**: Pushing a tag triggers `.github/workflows/release.yml` to test the Docker image, push to GHCR, and attach binaries to a GitHub Release:
  - `v1.2.3-rc.1` → Prerelease + `:rc` Docker tag
  - `v1.2.3` → Stable/Latest release + `:latest` Docker tag
- **Migration**: The Go version uses a fresh session, counters, and settings; it does not import the previous TypeScript app's JSON state.
