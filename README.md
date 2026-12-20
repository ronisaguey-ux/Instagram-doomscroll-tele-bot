# Instagram doomscroll Telegram bot

Have you ever saved something interesting you wanted to send to your agent later but was too lazy to, this fixed that, send any insta/yt/tt link to this bot and ur agent gets a clean transcription to use it

A private Telegram bot that turns forwarded Instagram links into a local,
searchable text inbox for AI agents.

## reel-inbox

The project lives in [`reel-inbox/`](reel-inbox/README.md): a Go daemon polls
the bot, a Python worker downloads the media and extracts caption, transcript
and on-screen text locally, a TypeScript MCP server exposes the result to
agents over stdio. Nothing is uploaded anywhere; `/send` is the only thing
that wakes the agent.

Quick start:

```sh
cd reel-inbox
cp .env.example .env    # fill TELEGRAM_BOT_TOKEN
make setup && make check
make run-daemon
```