# ArcaneLionfish

A private Telegram uploader written in Go. It uses gotd/td over MTProto, one FIFO transfer worker and SQLite. It forwards existing Telegram media directly and streams HTTP downloads to temporary disk before uploading the original as a document.

## Fast installation

For a Docker host, use the prebuilt Linux amd64 image from a published release. It includes libvips and skips compilation and apt installation on the host. The first pull still downloads the runtime libraries. Copy the image reference from the release notes into the command below. Sign in to GHCR first if the package is private.

```sh
export BOT_IMAGE=ghcr.io/fluxonide/arcanelionfish:v1.0.0
docker compose -f compose.release.yaml up -d --pull always
```

The tag above is an example. Run from the project directory with your existing .env to reuse the same Compose project and named data volume. For a managed Docker host, choose a prebuilt image deployment and use the published image reference. A Git deployment using the Dockerfile still builds from source.

### Native Linux amd64 archive

Download `arcanelionfish-linux-amd64.tar.gz` and `SHA256SUMS` together. The archive includes the executable, example configuration, README and license. Use a compatible glibc Linux host with CA certificates. Install libvips once for previews. Go and a compiler are only needed to build from source.

```sh
sha256sum -c SHA256SUMS
tar -xzf arcanelionfish-linux-amd64.tar.gz
test -f .env || cp .env.example .env
# Set credentials in .env before starting the bot.
./arcanelionfish
```

Keep your existing .env and data directory when upgrading. Stop the previous instance before replacing the executable. The archive never contains those private files.

### Building releases

Run `make dist` from the repository root on Linux amd64 with the build dependencies below and GNU Make. The output is in `dist/`. Run `./dist/arcanelionfish` from the root to use your local configuration.

Push a version tag on a commit containing `.github/workflows/release.yml`. GitHub Actions tests the Linux amd64 image, publishes it to GHCR and attaches the native archive and checksum to a GitHub Release. It creates the release automatically. If the release already exists, the workflow updates the assets and preserves its notes.

| Tag example | GitHub Release | Docker tags |
| --- | --- | --- |
| `v1.2.3-rc.1` | Prerelease | `v1.2.3-rc.1`, `rc` |
| `v1.2.3` | Stable and latest | `v1.2.3`, `latest` |

For a release candidate, run these commands from the commit you want to publish.

```sh
git tag v1.2.3-rc.1
git push origin v1.2.3-rc.1
```

For a stable build, use `v1.2.3` in both commands. Replace the examples with unused version numbers. Each successful publication updates only its own Docker alias. Pin an exact tag to keep a deployment on one version. The workflow requires package and repository content write access. Regular branch pushes do not publish releases.

## Project layout

The entry point is `cmd/bot/main.go`. Start the bot with `go run ./cmd/bot`. Packages under `internal/` handle Telegram commands and progress (`bot`), downloads and uploads (`transfer`), scheduling (`queue`), Telegram pacing (`ratelimit`), SQLite (`storage`) and environment settings (`config`). Tests live alongside each package. Run commands from the repository root so the bot finds its existing `.env` and `data/`.

## Run on Linux

Use Go 1.24 or newer, a C compiler, CGO for SQLite and the libvips CLI for previews. Install `libvips-tools` on Debian/Ubuntu or `libvips` on Arch. Docker includes the CLI. If you already have a .env file, keep it. Otherwise copy .env.example to .env and fill in the credentials.

- Set API_ID and API_HASH from my.telegram.org and BOT_TOKEN from BotFather.
- Set ADMIN_ID to your user ID and LOG_CHANNEL_ID to the numeric channel ID, including the -100 prefix if present. Give the bot permission to post and, for /del, delete messages.
- ALLOWED_USERS accepts comma-separated user IDs. An empty value allows only the administrator.
- PORT enables readiness checks at / and /health. The Docker image defaults to port 10000.

Stop any previous instance before starting the bot. Run one replica.

```sh
go test ./...
go build -ldflags="-s -w" -o arcanelionfish ./cmd/bot
GOMEMLIMIT=256MiB GOMAXPROCS=1 ./arcanelionfish
```

Alternatively run `docker compose up -d --build`. Compose uses a named volume for /app/data. Native runs store settings, counts and the Telegram session in ./data. Keep these files private. Native runs accept GOMEMLIMIT in MiB and GOMAXPROCS from .env. Shell variables take precedence.

## Private chat commands

Open /start for Transfers, Settings and How to send. Transfers shows your queue and published count. Settings lets you switch previews and language. The Source button opens the hosted list. Cancel all asks for confirmation and affects only your transfers. The /cancel command still acts immediately.

The progress bar counts finished items, including failed attempts after retries. The file number identifies the current transfer. The time estimate uses the average time per finished item.

| Input | Result |
| --- | --- |
| One or more HTTP(S) links | Publish each original with its source link |
| A .txt document or /dl LIST_URL | Process a whitespace-separated list of links |
| /s TEXT or /send TEXT | Post a formatted channel heading with HTML links and no link preview (admin) |
| /s URL optional caption or /send URL optional caption | Publish a file with a formatted caption (admin) |
| Telegram photo or document, including videos | Forward the original message where Telegram permits forwarding |
| /settings on or /settings off | Enable or disable image previews |
| /settings en or /settings zh | Choose English or Chinese |
| /stats | Show your successful publication count |
| /cancel | Stop your current job and remove your pending jobs |
| /del FIRST_LINK LAST_LINK | Admin only. Delete up to 100 messages inclusively using two ordered https://t.me/c/CHANNEL/ID links from the configured channel |

Use /s and /d as aliases for /send and /dl. Put commands at the start of a line. Each heading is posted before its list is downloaded. The next pair waits for that list to finish, even if some files failed. One live message follows the current list across all batches and becomes the combined summary.

```text
/s #album First title

<a href="https://example.org/first">Source</a>
/d https://example.org/first.txt
/s #album Second title

<a href="https://example.org/second">Source</a>
/d https://example.org/second.txt
```

Hosted lists can include surrounding text. Image previews include the source URL even if you supplied a caption. Avoid private or signed links that should stay out of the channel.

## Resource and hosting limits

- Up to 32 waiting jobs, 500 items per list and 256 KiB per list. Queued jobs live in memory and are lost on restart.
- One active file, two Telegram upload workers, up to three HTTP attempts with a 45-minute timeout each. Telegram flood waits pause new requests across the main and download connections for the requested duration plus one second. Slow mode pauses the affected request group. Channel posts are spaced at least three seconds apart. Cooldowns and queues are in memory. The live message checks for changes every five seconds. Refresh requests an immediate update at most once every two seconds, subject to Telegram cooldowns. Batch changes and completion appear immediately.
- Allow disk space in TMPDIR for the largest download, up to 2000 MiB. Use disk-backed storage. A memory-backed temporary directory counts against RAM. Linux releases the file on close or process exit.
- For JPEG, PNG and WebP links, libvips creates a separate JPEG at quality 65, up to 1280 × 1280 without upscaling. It reduces resolution and quality if the result exceeds 1,000,000 bytes. The bot posts the photo with its source link, waits three seconds, then replies to it with the untouched original as a file. If Telegram rejects the photo, the bot retries and tries a 1024-pixel preview. If preview processing or delivery fails, it logs the error and sends the original alone. GOMEMLIMIT applies to Go and excludes the libvips subprocess.
- Render and Railway use the Dockerfile. Render Free can sleep while the bot waits for Telegram, and local state can disappear on redeployment. For continuous service use an always-on host with persistent /app/data and enough outbound bandwidth. Cloudzyro deployment is unverified.

## Migration and checks

The Go version starts a separate session and fresh counters and settings. It does not import the previous TypeScript app’s JSON cache or settings.

Run `go vet ./...` and `go test -bench Stream -benchtime=1x -benchmem ./internal/transfer` for local checks. The benchmark streams 100 MiB from a local HTTP server without contacting Telegram. For a live check use a private test channel and confirm /stats, a small /send upload, a preview and /cancel before trying large batches.
