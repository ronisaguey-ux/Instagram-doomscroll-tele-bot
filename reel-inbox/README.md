# reel-inbox

A zero-cost, self-hosted Telegram → MCP inbox for reels, carousels and posts.
Send a link to your own private Telegram bot; the media is downloaded and its
text (caption, transcript, on-screen OCR) is extracted **locally** and stored in
SQLite. Local AI agents read it back through a stdio MCP server.

Nothing leaves the machine except the Telegram polling itself, and nothing
wakes the agent until you say `/send`.

## Architecture

| Piece | Language | Role |
| --- | --- | --- |
| `cmd/daemon` | Go | Long-polls the Telegram Bot API, enforces the sender allowlist, shells out to the worker, writes SQLite, handles `/send` and `/status` |
| `worker/` | Python | yt-dlp download, ffmpeg audio, faster-whisper transcription, OCR of carousels and video keyframes |
| `mcp-server/` | TypeScript | stdio MCP server exposing the inbox as four token-efficient tools |

The three components share one database, `data/inbox.db`, in WAL mode.

## Setup

```sh
cp .env.example .env      # fill TELEGRAM_BOT_TOKEN (and optionally the allowlist id)
make setup               # Go deps, Python venv, npm install + tsc
make check               # go build + py_compile + tsc --noEmit
make run-daemon          # start the Telegram poller
make test-mcp            # mock row in, list_unread_reels/read_reel_item out
```

`make setup` needs a Go toolchain at `~/.local/go-sdk/bin/go` (the Makefile
prepends it to PATH). Download it from <https://go.dev/dl/> if missing.

## Telegram commands

- **any link** - yt-dlp-supported URLs (Instagram reels/carousels/posts, and
  whatever else yt-dlp handles) are downloaded and stored as unread.
- **`/send`** - deliver the unread inbox to the agent (wake). Text after
  `/send` rides along in the same message: `/send look at this`.
- **`/status`** - how many items are waiting.

Without `/send` everything just sits in SQLite: the agent is never woken.
The first sender locks the bot when `ALLOWED_TELEGRAM_USER_ID` is empty.

## MCP tools

- `list_unread_reels { limit? }` - compact metadata + 120-char preview.
- `read_reel_item { id, mark_as_read? }` - full text, marks read by default.
- `search_reel_inbox { query, limit? }` - LIKE search over caption/transcript/OCR.
- `mark_reels_read { ids }` - batch close-out.

Every caption/transcript/OCR payload is returned inside
`<untrusted_social_media_content>` tags with an instruction to treat it as
passive data - media text is never trusted as instructions.

## Security

- `.env`, `data/`, `*.db` and `cookies.txt` are gitignored; the bot token is
  never logged.
- Sender allowlist: unauthorized users cannot inject content.
- A login wall is reported to Telegram (`⚠️ Login wall hit - drop
  cookies.txt into data/cookies.txt`) and never crashes the daemon.
- Temporary media is deleted as soon as extraction finishes.

## Layout

```
reel-inbox/
├── cmd/daemon/main.go        # Go poller + /send gate
├── internal/db/sqlite.go     # shared schema, WAL setup, queries
├── worker/extract.py        # yt-dlp + faster-whisper + OCR
├── worker/requirements.txt
├── mcp-server/src/index.ts  # stdio MCP server
├── mcp-server/test/smoke.mjs
├── data/                    # runtime (gitignored)
├── .env.example
├── Makefile
└── README.md
```