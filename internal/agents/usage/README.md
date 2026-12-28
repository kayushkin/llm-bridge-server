# usage (formerly usage-store)

`internal/agents/usage`, package `usage`. It was the standalone usage-store until it moved into llm-bridge-server; on 2026-11-27 its package, route prefix, Postgres module, settings and import subcommand took the name `usage`. Its record ids did not change.

How much of each subscription's limit is used, and what each Anthropic API key
has cost. It runs inside llm-bridge-server, mounted at `/usage/` with the
paths below behind the prefix, as operator routes. The server's one-shot router
reads `GET /api/usage/limits` in process before each routed call, and skips a
model whose subscription has a fresh window at 100%.

Records live in the Postgres module `usage` (role `usage_module`): limit
snapshots, spend keys, daily spend, top-ups, and the spend snapshots an older
version wrote. `llm-bridge-server import-usage -sqlite <file>` copies a
standalone usage-store's SQLite file into the module, keeping every id.

## Packages

- `usage`: the store.
- `anthropic`: reads Claude's OAuth subscription usage from
  `https://api.anthropic.com/api/oauth/usage` with the token in
  `~/.claude/.credentials.json`: its window fields, and its `limits` list,
  which also names limits on one model (`weekly_scoped`, such as Fable's share
  of the week). Such a window carries a `scope` (`kind`, the provider's
  `model_id` when it sends one, and `model_label` for display); it full does
  not use the subscription up, so the one-shot router and the New session menu
  leave it out of their gate. An entry of a shape it does not know (a surface
  scope, no percent, an unreadable reset time) fails the read and names it.
- `codex`: starts `codex app-server` (the Codex CLI's JSON-RPC interface) for
  each call: `account/rateLimits/read` for the limits and the account's reset
  credits, and `account/rateLimitResetCredit/consume` to use one. The CLI holds
  and refreshes its own login, so usage-store holds no OpenAI token.
  `codextest` stands in for the app-server in tests, so no test asks a real
  account anything.
- `devin`: reads the billing cycle's ACUs used and the ACU limit from the
  account status the Devin CLI caches each time it starts a session
  (`user_status.*.bin` in `usage.devin_status_directory`). Devin answers the
  limit through no command or ACP method; the cached payload is an
  undocumented protocol buffer whose fields were matched against Devin's own
  `/usage` panel, and the reader names any field it cannot find. The snapshot
  time is when the CLI fetched it, so it goes stale when no Devin session has
  started for a while. The cycle's reset time is not in it. A plan with no ACU
  cycle (Devin's Free plan) carries neither ACU field, and the read fails
  naming the plan.
- `limitsrefresh`: decides when each provider is read.
- `spend`: reads per-key spend from Anthropic's admin API; `spendrefresh` finds
  the admin key in auth-store and reads spend on an interval.
- `httpapi`: the routes.

## Routes

| Method | Path | Purpose |
|---|---|---|
| GET | `/api/usage` | Token totals (`day` / `week` / `month`) from model-store's old daily usage rows, which nothing writes now |
| GET | `/api/usage/sessions/{id}/weekly-share` | Session cost before resets, conversion rate and account reading. 204 without a fresh weekly window |
| GET | `/api/usage/limits` | Latest snapshot for every provider |
| GET | `/api/usage/limits/{provider}` | Latest snapshot for one provider |
| GET | `/api/usage/limits/{provider}/history?window=&since=&until=&limit=` | Snapshot history (for graphing), with each window's `used`, `limit`, `unit` and `scope`. A bound that is not a whole number, or is negative, is 400 |
| POST | `/api/usage/limits/refresh?provider=anthropic\|codex\|devin` | Read one provider now and keep the snapshot |
| POST | `/api/usage/limits/watch` | The usage page is open: read limits on the watched interval for a while. 204. |
| GET | `/api/usage/spend/keys` | Per-account, per-key spend with top-ups and remaining credit. A store read that fails answers 500 naming the provider and the read, never figures it could not read |
| GET | `/api/usage/spend/keys/{provider}/{api_key_id}/raw` | The provider's last answer about one key |
| POST | `/api/usage/spend/refresh?provider=anthropic` | Read per-key spend now |
| GET · POST | `/api/usage/spend/topups` | List (`?provider=`) or record credit bought |
| DELETE | `/api/usage/spend/topups/{id}` | Delete one top-up |
| GET | `/api/usage/reset-credit-uses?provider=codex&limit=` | Tries to use a reset credit, newest first (20 by default, at most 200) |
| POST | `/api/usage/reset-credit-uses` | A person uses one of Codex's reset credits: `{"provider":"codex","credit_id"}` |
| POST | `/api/usage/reset-credit-uses/{id}/retry` | Ask Codex again about a try that got no answer, with its key |
| GET | `/health` | Liveness |

## Session share of the weekly allowance

The header shows the session's API price equivalent. The percentage estimates
how much of a weekly allowance that work took. Opening the breakdown shows
the provider's current account reading separately. Neither changes a budget,
the routing rules or the provider's meter.

For the last 28 days the server matches each complete hour of recorded session
cost growth to weekly readings within 15 minutes of each end of the hour.
It uses the harness catalog to group sessions by provider and skips hours
with no recorded cost, missing readings or a full meter. The rate is the sum
of matched dollars divided by the sum of the meter increases. It takes at
least five percentage points to show a rate. Work outside the bridge, the
mix of models and provider rounding can all affect the estimate.

A plan or tier change, a meter drop, a reset time moving by more than 15
minutes on a used window, a scheduled reset or a successful credit starts a
new period. Only scheduled resets and confirmed credits on the same plan
and tier can reuse the preceding rate samples while the new period has too
little data. A session crossing a boundary uses its recorded cost at that
instant. For an unexplained change the boundary is the first changed reading.
The header adds the resulting shares, which can exceed 100%. If any part
lacks a rate, it leaves the total share blank.

Regenerate the response type with `./generate-ts.sh` from this directory.

## Reset credits

Codex grants resets of its limits, which a person may use before the windows
reset by themselves. Each read of Codex's limits keeps what Codex said about
them beside the windows, sharing the reading's `snapshot_at`
(`reset_credit_snapshots`, `reset_credit_snapshot_credits`), and the limits
answer carries it as `reset_credits`: `available_count`, and `credits`, each
with Codex's own `id`, `reset_type`, `status`, `granted_at`, `expires_at`,
`title` and `description`. `credits` is null when Codex sent only the count,
and may hold fewer than the count. A reading that said nothing about them has
no `reset_credits`. Anthropic's usage answer has no such field (checked
2026-12-13).

Using one is for good, so:

- **Only a person under their own sign-in may**: the internal service acting
  as nobody, a session's agent (session agent token or posting token) and a
  connected server are 403 `person_required`.
- **Only a credit the latest reading lists as `available`**: anything else is
  409 `reset_credit_not_available`, saying what that reading says.
- **Every try is recorded before Codex is asked** (`reset_credit_uses`): who
  asked, when, the credit, and a new idempotency key, then Codex's own outcome
  word (`reset`, `nothingToReset`, `noCredit`, `alreadyRedeemed`), or why no
  answer came. One try runs at a time for a provider (409
  `reset_credit_use_running`). Codex is asked even when the page that asked
  closes.
- **A try with no answer may have used the credit**, so it is never started
  afresh: the retry route sends the same key, and Codex answers
  `alreadyRedeemed` if the first try went through. A try is retried once; its
  retry can be retried in turn. A try still running when the server starts was
  cut off by the restart and is marked `interrupted`, with the same retry.
- After an answer, Codex's limits are read again and kept, and the answer
  carries them; a failed read is `limits_read_error`, and the try's record
  stands.

## Settings and background reads

The settings are llm-bridge-server's, `usage.*` in
`internal/config/usage_and_eval_settings.go`, read at start.

- **Limits** are read in the background while
  `usage.limits_refresh.enabled` is on (on by default). Each provider is
  read every `usage.limits_refresh.idle_interval` (15m), and every
  `watched_interval` (2m) while the usage page has called `/limits/watch` within
  `watcher_expiry` (3m). A failed read waits one watched interval, doubling up to
  the idle interval. Anthropic's usage endpoint shares its rate limit with every
  Claude Code process on the login, which is why nothing reads it faster.
  Codex limits need `usage.codex_command`, Devin's `usage.devin_status_directory`.
- A window counted in units (Devin's `cycle`) carries `used`, `limit` and
  `unit` beside `used_percent`.
- `usage.devin.usd_per_acu` is editable (`PUT /settings/{key}`) and read only
  by the usage page, to turn ACUs into dollars and back.
- A snapshot is stale three idle intervals after it was taken; the routes set
  `stale_after` when they answer.
- **Spend** is read while `usage.spend_refresh.enabled` is on (on by default): at
  start the server lists auth-store's Anthropic credentials (`auth_store.url`,
  `auth_store.token`), resolves each `api_key` one and takes the first whose key
  starts `sk-ant-admin`; every resolve shows in auth-store's audit trail. It
  reads every `usage.spend_refresh.interval` (1h). Tokens are
  priced at the model registry's rates (`/models/`), whatever day they were
  used on; a model with none there counts as $0 and is logged.

## Snapshot rows

`limit_snapshots` rows are only ever added: one row per window per read, and a
provider's latest snapshot is the rows sharing its newest `snapshot_at`. Most
codex rows repeat the one before. The history route has no default page size,
so always send `limit` and `since`.
