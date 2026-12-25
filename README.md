# ArcaneLionfish

A private Telegram uploader written in Go. It uses gotd/td over MTProto, one FIFO transfer worker and SQLite. It forwards existing Telegram media directly and streams HTTP downloads to temporary disk before uploading the original as a document.

## Run on Linux

Use Go 1.24 or newer, a C compiler, CGO for SQLite and the libvips CLI for previews. Install `libvips-tools` on Debian/Ubuntu or `libvips` on Arch. Docker includes the CLI. If you already have a .env file, keep it. Otherwise copy .env.example to .env and fill in the credentials.

- Set API_ID and API_HASH from my.telegram.org and BOT_TOKEN from BotFather.
- Set ADMIN_ID to your user ID and LOG_CHANNEL_ID to the numeric channel ID, including the -100 prefix if present. Give the bot permission to post and, for /del, delete messages.
- ALLOWED_USERS accepts comma-separated user IDs. An empty value allows only the administrator.
- PORT enables readiness checks at / and /health. The Docker image defaults to port 10000.

Stop any previous instance before starting the bot. Run one replica.

```sh
go test ./...
go build -ldflags="-s -w" -o arcanelionfish .
GOMEMLIMIT=256MiB GOMAXPROCS=1 ./arcanelionfish
```

Alternatively run `docker compose up -d --build`. Compose uses a named volume for /app/data. Native runs store settings, counts and the Telegram session in ./data. Keep these files private. Native runs accept GOMEMLIMIT in MiB and GOMAXPROCS from .env. Shell variables take precedence.

## Private chat commands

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

Use /s and /d as aliases for /send and /dl. Put commands at the start of a line. Each heading is posted before its list is downloaded. The next pair waits for that list to finish, even if some files failed. Multiple lists get separate progress messages and a combined summary.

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
- One active file, two Telegram upload workers, up to three HTTP attempts with a 45-minute timeout each. Telegram flood waits pause the affected call. Progress updates are throttled to ten seconds.
- Allow disk space in TMPDIR for the largest download, up to 2000 MiB. Use disk-backed storage. A memory-backed temporary directory counts against RAM. Linux releases the file on close or process exit.
- JPEG, PNG and WebP previews are limited to 8 megapixels and 32 MiB of input. The JPEG fits within 1280 × 1280 and 1 MiB. Larger images and failed previews fall back to the original. GOMEMLIMIT is a soft Go runtime target.
- Render and Railway use the Dockerfile. Render Free can sleep while the bot waits for Telegram, and local state can disappear on redeployment. For continuous service use an always-on host with persistent /app/data and enough outbound bandwidth. Cloudzyro deployment is unverified.

## Migration and checks

The Go version starts a separate session and fresh counters and settings. It does not import the previous TypeScript app’s JSON cache or settings.

Run `go vet ./...` and `go test -bench Stream -benchtime=1x -benchmem` for local checks. The benchmark streams 100 MiB from a local HTTP server without contacting Telegram. For a live check use a private test channel and confirm /stats, a small /send upload, a preview and /cancel before trying large batches.
