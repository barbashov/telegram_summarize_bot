# Telegram Summarize Bot

Telegram bot that summarizes group chat messages using LLM APIs (OpenRouter, OpenAI, or OpenAI Codex subscription).

## Features

- Topic-based summaries with a short TL;DR plus per-topic breakdown
- Summarizes messages from a configurable time window (default: last 24 hours)
- Optional per-request override: `@bot summarize 12`
- **Multiple LLM backends**: OpenAI-compatible Completions API (OpenRouter, LiteLLM, etc.), OpenAI Responses API, or OpenAI Codex subscription via OAuth
- **Daily scheduled summaries** — bot automatically posts a morning digest (quiet days accumulate for up to 72 hours by default); configurable per group (`@bot schedule HH:MM`); admins can also trigger an immediate unscheduled summary with `@bot schedule now`. A failed digest (LLM outage, bot can't post) is retried every 30 minutes, at most 3 attempts per day
- Per-group additional summary instructions, managed from admin private DMs with `/instructions`
- Group allowlist (bot ignores non-configured groups)
- Rate limiting (1 request per minute per group)
- Forwarded messages are stored with original author attribution and never treated as commands
- Reply thread context in LLM prompts — reply-to relationships surface inline as `↩ a3f2b1c4: "quoted text"` (configurable via `REPLY_THREADS`)
- **Pseudonymized chat history** — stored group messages are attributed with an 8-char anonymous hash (HMAC-SHA256, group-scoped, non-reversible)
- **Image recognition** — when the configured model supports vision (e.g. `gpt-6-sol` or `gpt-5.6-sol` via OAuth, `gpt-4o`, `claude-3*`), photos and image documents (Twitter/Reddit/HN screenshots, cat pictures, etc.) are fed to the model at summarize time and inlined into the summary as short Russian descriptions. Results are cached by Telegram's content-stable `file_unique_id`, per vision model and steering prompt, including across groups.
- Automatic message cleanup (configurable retention period)
- Optional startup/shutdown alerts to admin users
- **URL summarization** in admin private DMs — send a link, get a summary (with SSRF protection)
- Admin private commands (`/status`, `/groups`, `/instructions`, `/usage`): runtime metrics, dynamic group management, per-group summary instructions, and token-usage / Codex-quota reporting
- SQLite persistence for chat history, queued commands, and summary delivery progress
- Graceful shutdown

## Setup

1. Copy `.env.example` to `.env` and fill in your credentials:
   ```bash
   cp .env.example .env
   ```
2. Get your **Telegram Bot Token** from [@BotFather](https://t.me/BotFather).
3. Configure your LLM provider (see [LLM Modes](#llm-modes) below).
4. Set `ALLOWED_GROUPS` to seed the initial group allowlist (stored in DB; can be managed at runtime via `/groups`).
5. If you want admin users (lifecycle alerts, group management, per-group summary instructions), set `ADMIN_USER_IDS` to Telegram user IDs that already started a private chat with the bot.

### LLM Modes

The bot supports three LLM backends, selected via `LLM_MODE`:

#### Completions API (default)

Works with any OpenAI-compatible endpoint (OpenRouter, LiteLLM, Ollama, etc.).

```bash
# .env
LLM_MODE=completions
LLM_TOKEN=your-api-key
LLM_ENDPOINT=https://openrouter.ai/api/v1  # default
MODEL=meta-llama/llama-3.3-70b-instruct
```

#### OpenAI Responses API

Uses OpenAI's newer Responses API directly.

```bash
# .env
LLM_MODE=responses
LLM_TOKEN=sk-your-openai-key
MODEL=gpt-4o
```

#### OpenAI Codex (OAuth)

Uses an OpenAI Codex subscription with OAuth authentication. No API key needed — authenticate via the **device flow**:

```bash
# First, authenticate:
./telegram_summarize_bot openai auth
# Open the printed URL on any device, enter the printed code, then add to .env:
LLM_MODE=oauth
MODEL=gpt-6-sol
# Optional: override Codex client version header if a model requires newer client.
# OAUTH_CODEX_VERSION=0.161.0
```

The `openai auth` command uses the OpenAI Codex device authorization flow: it prints a verification URL (`https://auth.openai.com/codex/device`) and a one-time code, then waits while you open that URL on any device (phone, laptop) and enter the code. Because it needs no local browser and no inbound callback port, it works on headless/remote hosts over SSH. Once you sign in, the command saves tokens locally and prints available models with suggested `.env` config. Tokens are refreshed before expiry and renewed once after a rejected OAuth request.
If OAuth requests return `The '<model>' model requires a newer version of Codex`, increase `OAUTH_CODEX_VERSION` (default `0.161.0`). The ChatGPT backend gates models by this client version — e.g. the `gpt-5.6-*` family requires at least `0.144.0`, the `gpt-6*` family at least `0.161.0`.

## Running

### Locally

Use Go 1.27.5 or later and a separate bot token for a local instance when production is running.

```bash
go mod download
go run main.go
```

### Docker Compose

```bash
docker compose up -d
```

The compose file references the pre-built image from GHCR (`ghcr.io/barbashov/telegram_summarize_bot:main`) and includes a **Watchtower** sidecar that polls for new image digests every 60 seconds. Once Watchtower is running, every push to `main` automatically triggers a restart on the server after CI publishes the image. The Docker health check uses a heartbeat refreshed after successful polling and storage. The separate three-minute watchdog exits on a stalled loop. A responsive loop keeps retrying during network outages. Admins receive a recovery notice after an API outage of at least three minutes.

To check Watchtower activity:
```bash
docker logs watchtower
```

### From GHCR (manual pull)

```bash
docker pull ghcr.io/barbashov/telegram_summarize_bot:main
```

## Telegram Bot Setup

1. Add the bot to your group.
2. Disable **Group Privacy** for the bot via [@BotFather](https://t.me/BotFather) -> Bot Settings.
3. Give the bot admin permissions, or at least permission to read messages.
4. Either set `ALLOWED_GROUPS` in your `.env` (seeds the DB on first run), or use `/groups add <group_id>` in a private chat as an admin user.
5. Mention the bot in group messages, for example `@your_bot summarize`.

If someone opens a private chat with the bot, it replies with setup guidance instead of handling commands there.

### Private Commands (admin users only)

Users listed in `ADMIN_USER_IDS` can send the following commands in a private chat with the bot:

#### `/help`

Shows the list of available admin private commands.

#### `/status`

Runtime health report:

- Uptime, last successful Telegram poll, consecutive API failures, outage duration and update storage errors since startup
- Unfinished commands and oldest age, pending deliveries, 24-hour delivery, failure, retry and plain-text fallback counts
- Vision cache hits and active image requests since startup
- Telegram API, LLM, and DB latency (min / mean / p95 / max) with traffic-light indicators
- Message and summarization counters
- Rate-limit hit count
- Error counts by type
- Recent error ring buffer (last 10 entries)

#### `/groups` — dynamic group management

| Command | Description |
|---------|-------------|
| `/groups` | List all known groups with ✅ (allowed) / ❌ (not allowed) status |
| `/groups add <group_id>` | Add group to the allowed list |
| `/groups remove <group_id>` | Remove group from the allowed list |

Groups become "known" when the bot is added to them or when a message is received from them. When the bot is added to a new group, all admin users are notified in private with the group name and the `/groups add` command to use.

The allowed-group list is stored in the database and is authoritative at runtime. `ALLOWED_GROUPS` in `.env` is used only to seed the database on first run (or after an upgrade from a version without this table).

#### `/instructions` — per-group summary instructions

Opens an interactive private-DM flow for configuring additional instructions for a group summary. Pick an allowed group, then choose `Edit` or `Clear`.

Reply to the edit prompt within 10 minutes to save the new text. Use `/cancel` to cancel.

The saved text is appended to the final summary prompt only. It can change emphasis or style, but it cannot override the bot's mandatory Russian JSON output rules. Only users listed in `ADMIN_USER_IDS` can use this command.

#### `/usage` — token usage and Codex quotas

Reports LLM token usage and (in OAuth/Codex mode) the account quota:

- **Token usage history** — totals for today / last 7 days / last 30 days (input, cache-read, output, calls), plus per-model and per-operation (clustering / summarizing / vision) breakdowns. Recorded going forward; history before this feature won't appear.
- **Account limits** (OAuth mode only) — the Codex **Session** (5h) and **Weekly** (7d) windows with percent remaining and reset times, parsed from the `x-codex-*` response headers the bot already receives.

Quota freshness uses a tiered strategy: the last captured snapshot if newer than `CODEX_QUOTA_TTL_SEC`; otherwise a best-effort poll of the Codex usage endpoint; otherwise a tiny throwaway request to read fresh headers. The same report is available from the command line via `./telegram_summarize_bot usage` (reads the bot's database; works while the bot is running).

#### URL summarization

Send a URL in a private message — the bot fetches the page, extracts the article text (using readability), and replies with a summary. Only admin users can use this feature; non-admins are ignored.

SSRF protection is built in: only `http`/`https` schemes and ports 80/443 are allowed, private/reserved IP ranges are blocked (including cloud metadata endpoints like `169.254.169.254`), DNS is pre-resolved and pinned to prevent rebinding, and redirect targets are re-validated.

Any user not in `ADMIN_USER_IDS` receives setup guidance instead of admin commands.

### Edited messages

Unlike deletions, Telegram **does** notify bots when a message is edited (the `edited_message` update). The bot subscribes to it and, on an edit, overwrites the stored text of that message in place (matched by group + message id), using Telegram edit time and update ID so an older edit cannot overwrite a newer one. Each accepted edit replaces the attachment list and caption atomically. A replaced photo uses its new image identity. Edits never trigger commands and never insert a new row — only already-stored messages are updated.

### Pruning deleted messages (`prune-deleted` CLI)

Telegram's **Bot API never notifies bots when a message is deleted** in a group (unlike edits; the only deletion update, `deleted_business_messages`, applies to Telegram Business accounts, not groups). So a message deleted in the chat stays in the bot's database until retention cleanup and would otherwise be included in summaries. There is no way to detect this live through the Bot API.

The `prune-deleted` CLI command reconciles the database against a **Telegram Desktop chat export** (Export chat history → JSON format), which contains only the messages that still exist. Messages present in the DB but absent from the export are treated as deleted and removed.

```bash
# Preview only (dry run) — shows what would be deleted:
./telegram_summarize_bot prune-deleted --file export.json --group -100123456789

# Actually delete (writes a JSON backup of removed rows first):
./telegram_summarize_bot prune-deleted --file export.json --group -100123456789 --apply

# Omit --group to list known group IDs the bot has seen.
```

- Matching is by Telegram `message_id` over the **id range the export covers** (`[min..max]` of the exported ids). Messages outside that range, or stored without a `tg_message_id` (very old rows), are left untouched.
- **Supergroups/channels only** (`-100…` group IDs): in basic groups the export's message ids come from the exporting user's own id sequence and don't match the Bot API ids the bot stores, so diffing would flag live messages as deleted. The command rejects non-supergroup ids.
- The export's own chat id is checked against `--group` (a mismatched export file is rejected); if the export carries no chat ID, deletion requires an explicit `--skip-chat-check`. A dry run prints a warning.
- **Edge case:** messages deleted *after* the newest surviving message can't be detected (no later message bounds the range). Export after the chat has newer activity to cover them.
- `--apply` writes a backup file `pruned-<group>-<unixtime>.json` with the format version, deleted messages, and their photo records. The delete transaction commits only after the backup is written.
- The command reads `DB_PATH` from config; point it at a copy first if you want to verify before touching the live database.

### Image retries

Temporary vision overload and rate limits are cached for five minutes, timeouts for ten minutes and other errors for 24 hours. An available provider `Retry-After` takes precedence. Expired file handles and cancelled operations are skipped. The next request after expiry can retry the image.

### Daily digests and manual summaries

Scheduled digests and manual summaries track delivered messages independently. A one-hour manual summary leaves unselected older messages available for a later 24-hour request. Progress is recorded for the exact batch only after its last part arrives. Existing checkpoints are respected on upgrade.

On each scheduled run the bot selects the oldest undelivered messages still in the configured window. With the default settings, six messages today and four tomorrow produce one digest tomorrow. A nonempty batch below the threshold is sent when the oldest message reaches 48 hours, before it would fall outside the 72-hour window at the next daily run. The window also applies after downtime and when enabling a schedule. Messages outside it or already deleted by retention cannot be recovered. A busy group may have more messages than fit in one batch. The remaining messages stay eligible while in the window.

### Delivery and recovery

The worker takes one command per chat at a time. If SQLite cannot save a generated result, it retries the write twice before rescheduling the command with exponential backoff. Regeneration can use additional LLM calls. Up to four pending deliveries can resume concurrently. Very long responses are capped at ten Telegram messages including an explicit truncation notice when needed.

Incoming updates are confirmed after their history or command is saved. Queued commands and pending summary parts are kept for up to 48 hours. Temporary delivery failures retry from the first unconfirmed part, including after a restart. Formatting errors retry that part as plain text. A lost Telegram response can lead to a duplicate of the unconfirmed part. Daily deliveries retry up to three times within their UTC day.


## Bot Commands

Commands are triggered by mentioning the bot in a group message:

| Command | Description |
|---------|-------------|
| `@bot summarize [hours]` | Summarize messages from the last N hours. Includes messages not yet covered by a successfully delivered manual summary. |
| **Reply** + `@bot` | Reply to a message and mention the bot to act on *that message* — the word `summarize` is optional. It summarizes link(s) in it, describes image(s), and/or summarizes its text (blended into one when several are present). If the message is part of a **reply chain**, the whole branch (root→target) is summarized: each ancestor's text, links, and images are included (within `REPLY_CHAIN_*` budgets), bounded by message retention. Plain text is summarized only above `REPLY_SUMMARIZE_MIN_CHARS`; unsupported media (video/voice/sticker/non-image file) gets a short notice. Honors the group's custom summarization instructions. |
| **Reply** + `@bot <prompt>` | Add a free-text prompt to steer the result, e.g. `@bot опиши мем`, `@bot how could we use this?`, `@bot read the text`. The prompt is sent to the vision model for images (see `VISION_STEERING`) and steers the text/link summaries; it also lets even a short replied message be answered. |
| `@bot s [hours]` | Shorthand for `summarize` (works in reply mode too) |
| `@bot sub [hours]` | Additional shorthand for `summarize` (works in reply mode too) |
| `@bot schedule` | Show current daily summary schedule |
| `@bot schedule on` | Enable daily summary at the default time (admins only) |
| `@bot schedule off` | Disable daily summary (admins only) |
| `@bot schedule HH:MM` | Enable daily summary at the given UTC time, e.g. `08:00` (admins only). If the bot was down (or a tick was missed) at that moment, the digest is caught up later the same day. If the run fails (LLM error, bot has no rights to post), it is retried every 30 minutes, up to 3 attempts; after that the day is skipped. |
| `@bot schedule now` | Trigger an independent summary of the last 24 hours immediately (admins only). Does not affect the daily digest — the scheduled run still fires at its usual time. |
| `@bot help` | Show available commands |

## Configuration

All configuration is via environment variables (`.env` file):

| Variable | Default | Description |
|----------|---------|-------------|
| `BOT_TOKEN` | *(required)* | Telegram Bot Token |
| `LLM_MODE` | `completions` | LLM backend: `completions`, `responses`, or `oauth` |
| `LLM_TOKEN` | *(required for completions/responses)* | API token for the LLM provider |
| `LLM_ENDPOINT` | *(mode-dependent)* | API endpoint (defaults: `https://openrouter.ai/api/v1` for completions, `https://api.openai.com/v1` for responses/oauth) |
| `MODEL` | `meta-llama/llama-3.3-70b-instruct` | LLM model |
| `OAUTH_TOKEN_DIR` | `./data` | Directory for OAuth token storage |
| `OAUTH_CLIENT_ID` | *(Codex CLI default)* | OAuth client ID (override for custom OAuth apps) |
| `OAUTH_CODEX_VERSION` | `0.161.0` | Codex client version header for `LLM_MODE=oauth`; increase if newer models require a newer Codex client |
| `ALLOWED_GROUPS` | *(optional)* | Comma-separated group IDs used to seed the `allowed_groups` DB table on first run. Ignored on subsequent starts. Malformed entries are dropped with a warning; if the value is set but contains no valid IDs, startup fails. |
| `ADMIN_USER_IDS` | *(optional)* | Comma-separated Telegram user IDs for admin users (alerts, `/groups`, `/instructions`). Falls back to `ALERT_USER_IDS` for backward compatibility. Same validation as `ALLOWED_GROUPS`. |
| `DB_PATH` | `./data/bot.db` | Path to SQLite database |
| `SUMMARY_HOURS` | `24` | Default time window for summarization (hours) |
| `RETENTION_DAYS` | `7` | Message retention period (days) |
| `MAX_MESSAGES` | `250` | Max messages per summary. Manual summaries take batches in storage order, show each batch chronologically, and advance the checkpoint after the entire summary reaches Telegram. |
| `TOPIC_MAX` | `5` | Max number of topics in a summary |
| `RATE_LIMIT_SEC` | `60` | Cooldown between summarize calls per group (seconds) |
| `DAILY_SUMMARY_HOUR` | `7` | Default UTC hour for daily scheduled summaries (0–23) |
| `DAILY_SUMMARY_MIN_MESSAGES` | `10` | Target number of pending messages, capped by `MAX_MESSAGES`. `@bot schedule now` ignores the threshold. |
| `DAILY_SUMMARY_WINDOW_HOURS` | `72` | Maximum scheduled lookback in hours, clamped to 24–168. Set 24 to skip quiet days without accumulation. Keep retention at least as long as this window. |
| `REPLY_THREADS` | `true` | Follow reply relationships: show ancestry context in 24h summaries and walk the reply chain for `@bot` replies (`true`/`false`) |
| `REPLY_THREAD_CONTEXT_DEPTH` | `3` | How many ancestor levels appear in the reply breadcrumb inside 24h-summary prompts |
| `REPLY_CHAIN_MAX_DEPTH` | `25` | Max messages walked up a reply chain when summarizing a replied-to thread (hard ceiling 25) |
| `REPLY_CHAIN_MAX_LINKS` | `5` | Max link fetch attempts across a whole reply chain |
| `REPLY_CHAIN_MAX_IMAGES` | `8` | Max distinct image description attempts across a whole reply chain |
| `URL_MAX_CHARS` | `64000` | Max extracted text chars for URL summarization |
| `REPLY_SUMMARIZE_MIN_CHARS` | `1000` | Minimum length (characters) for a replied-to plain-text message to be summarized on its own; shorter messages are reported as too short (ignored when the message also has a link or image) |
| `VISION_ENABLED` | `auto` | Image recognition: `auto` (detect from model name), `true` (force on), `false` (force off) |
| `VISION_STEERING` | `true` | Allow a reply prompt to be sent to the vision model so it re-examines the image for your ask (e.g. "describe the meme"). Cached per (image, prompt). Set `false` to disable steered vision calls (the prompt then only steers text); useful to cap vision spend |
| `VISION_MODEL` | *(empty)* | Override model for vision calls only; defaults to `MODEL` when empty |
| `IMAGE_CACHE_DAYS` | `90` | Retention for cached image descriptions; decoupled from `RETENTION_DAYS` because the same image often resurfaces months later |
| `IMAGE_MAX_BYTES` | `5000000` | Per-image size cap; larger uploads are skipped |
| `IMAGE_DESCRIBE_CONCURRENCY` | `4` | Max parallel vision calls per summarize run |
| `IMAGE_GLOBAL_CONCURRENCY` | `8` | Shared limit for concurrent image downloads and recognition across summaries and replies. Matching in-flight requests share one result. |
| `IMAGE_DESCRIBE_TIMEOUT_SEC` | `60` | Per-image vision call timeout (seconds) |
| `LLM_HTTP_TIMEOUT_SEC` | `180` | HTTP client timeout for all LLM requests (cluster, summary, vision) |
| `CODEX_QUOTA_TTL_SEC` | `900` | How long a cached Codex quota snapshot is considered fresh before `/usage` attempts a live refresh (OAuth mode) |
| `MODEL_CONTEXT_TOKENS` | *(auto)* | Context window for summary batch planning and `/usage`. Known model sizes are used for planning if unset. Unknown models keep the message limit alone. The prompt estimate uses one unit per Unicode character plus output and formatting reserves. Oversized single inputs return an error. |
| `ALL_PROXY` / `HTTPS_PROXY` | *(unset)* | Proxy URL for Telegram + LLM traffic (`socks5://host:port`, `http://host:port`) |

> **Migration note:** `OPENROUTER_API_KEY` and `OPENROUTER_URL` still work but are deprecated. Use `LLM_TOKEN` and `LLM_ENDPOINT` instead.

Note: Telegram bots can send private messages only to users who already started a chat with the bot.

`OPENROUTER_API_KEY` and `OPENROUTER_URL` are legacy aliases supported in `completions` mode. Use `LLM_TOKEN` and `LLM_ENDPOINT` for the Responses API.
