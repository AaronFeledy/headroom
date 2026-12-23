# Headroom usage server

The Go server polls enabled providers and serves cached usage to Headroom, Home
Assistant REST sensors, and compatible API clients. The `usage-server` binary,
configuration keys, environment variables, and API wire names remain compatible
with Claude Usage Widget deployments; legacy default config locations migrate
automatically.

## Managed installation

The managed distribution provides `headroom serve` for this server and
`headroom update` for verified self-updates. Install the CLI-only package with
`install.sh --cli` or `install.ps1 -CLI`; it contains no Qt dependencies. A
shared native desktop installation updates its desktop, CLI, and bundled server
together. Windows desktops can explicitly pair with a WSL CLI installation for
coordinated updates. See the [CLI and service guide](../docs/cli.md).

Existing standalone `usage-server` deployments remain supported. Their YAML,
service configuration paths, flags, and API do not change. Unmanaged binaries
and source checkouts use their original deployment method to update.

## Build

From `server/`:

```bash
go test -skip 'CodexResetEndpoint|ClaudeResetEndpoint|ConsumeResetCredit' ./...
go vet ./...
go build ./...
go build -trimpath -ldflags='-s -w -buildid=' -o usage-server ./cmd/usage-server
```

Cross-build the Windows local server from `server/`:

```bash
GOOS=windows GOARCH=amd64 go build -trimpath -ldflags='-s -w' -o usage-server-win-x64.exe ./cmd/usage-server
GOOS=windows GOARCH=arm64 go build -trimpath -ldflags='-s -w' -o usage-server-win-arm64.exe ./cmd/usage-server
```

## Run

Local-only default:

```bash
./usage-server
```

The default bind is `127.0.0.1:7823`. Off-loopback binds require bearer auth:

```bash
USAGE_AUTH_TOKEN='replace-with-a-long-random-token' \
  ./usage-server --listen-addr 0.0.0.0:7823
```

Call an authenticated remote server with:

```bash
curl -H 'Authorization: Bearer replace-with-a-long-random-token' \
  http://server.example:7823/api/v1/usage
```

Linux and WSL servers can also enable Headroom's SSH transport with
`--ssh-access` or `ssh_access: true`. The SSH login must use the same OS account
as the service. This adds a protected Unix socket to the existing server while
preserving its HTTP configuration. See the [SSH setup guide](../docs/ssh.md).

## Endpoints

- `GET /api/v1/usage` - array of cached provider usage entries.
- `POST /api/v1/usage/refresh` - asynchronously request an enabled-provider refresh
  with an empty body and no query. Returns `202` with `status: "accepted"` and
  `retry_after_seconds: 15`, or `status: "coalesced"` and a positive retry delay
  while a round is outstanding. Admissions have a process-wide 15-second cooldown:
  once the outstanding round completes, early requests return `429`,
  `error: "refresh rate limited"`, a positive `retry_after_seconds`, and
  `Retry-After`. Unavailable/stopping pollers or no enabled providers return `503`.
  Browser-origin headers are rejected; normal bearer/SSH authorization applies.
- `POST /api/v1/usage/look` - reads only providers that opt in (currently Muse).
  Send an empty body and no query. Returns `202` with `{"status":"reading"}` if a
  reading starts, or `204` with no body otherwise. It does not start a refresh
  round. The same browser-origin refusal and bearer/SSH authorization as refresh
  apply.
- `GET /api/v1/usage/{provider}` - one cached provider entry, for example `Claude`, `codex`, or URL-encoded `Claude%20(Work)`.
- `GET /api/v1/health` - server status, version, and provider health.
- `GET /api/v1/providers` - running state for all eight built-in providers in usage order,
  including disabled providers, configuration locks, current terms notices, and
  the command-line tool Antigravity runs (`cli`).
- `PUT /api/v1/providers/<id>/enabled` - save and apply `{"enabled":true}` or
  `{"enabled":false}` without restarting. Muse requires the current notice
  ID in `terms_accepted` when enabling. The reply reports `changed` for runtime and
  `config_saved` as `confirmed`, `unconfirmed`, or `unchanged`. Extra Claude accounts
  are not listed and are not affected by toggling the default Claude provider.
- `PUT /api/v1/providers/cursor/credentials` - memory-only Cursor credential push with exactly one of `cookie` or `access_token`. Cookies may include `source_name` (trimmed, 1–40 characters, no controls); access tokens may not.
- `GET /api/v1/tls/proof?nonce=<64 hex>` - unauthenticated TLS identity proof; available only over HTTPS when a bearer token is configured.
- `PUT /api/v1/providers/grok/credentials` - memory-only Grok browser credential push with exactly one JSON field: `cookie`.
- `PUT /api/v1/providers/muse/credentials` - memory-only [Muse](#muse) browser sign-in push: `cookie` holds the `hatch_sess` value, bare or as `hatch_sess=<value>` (at most 4096 bytes), with an optional `source_name` as for Cursor. Returns `404` unless Muse is enabled.
- `POST /api/v1/providers/codex/reset` - explicitly confirmed banked reset for ChatGPT. Requires JSON fields `request_id` (UUID), `confirmed` (`true`), and the 64-character lowercase `account_fingerprint` from the latest successful usage response. New requests require fresh weekly usage of at least 90% and an available banked reset. Browser-origin requests are rejected.
- `POST /api/v1/providers/claude/reset` - explicitly confirmed banked reset for Claude. Uses the same three JSON fields and browser-origin rejection as the Codex route, plus an optional `kind`. A kind identifies exactly which banked reset to redeem; without it, the request is refused with `409` when more than one kind has resets available. New requests require fresh successful Claude usage, a positive available count, `usable_now: true`, and a matching account fingerprint.

The provider directory and on/off routes reject browser-origin requests; the PUT
requires `application/json` and a strict JSON body of at most 1 KiB. Both routes
require HTTPS or the trusted SSH socket when the server has a bearer token.
Plain HTTP then returns `403 tls_required` even with a valid token. A reverse
proxy that terminates TLS and forwards plain HTTP is refused; forwarding headers
do not establish trust. Tokenless loopback requests are allowed.

Each directory entry, and the `provider` in the PUT reply, has an additive `cli`
field. It is an object for Antigravity and `null` for the other seven providers:

```json
"cli": {
  "command": "agy",
  "state": "managed",
  "version": "1.5.26",
  "installable": true,
  "platform": "linux_amd64",
  "install_dir": "/home/me/.local/share/headroom/tools/antigravity/linux_amd64",
  "install_command": null
}
```

- `state` is `present` when the server found your own `agy`, `managed` when it
  uses [Headroom's copy](#muse-code-and-antigravity), and `missing` when it
  found neither.
- `version` is the version of Headroom's copy. It is `null` for `present` and
  `missing`, and when the copy's version is unknown.
- `installable` says whether Headroom's copy supports the server's platform:
  Linux, macOS, or Windows on x86_64 or ARM64 (Linux ARM64 only with 4 KiB
  pages). `platform` is that platform's key, with `_musl` added on a musl
  Linux, or `null` when unsupported.
- `install_dir` is the folder Headroom's copy uses on the server's computer,
  whether or not a copy is there, or `null` when it is unknown.
- `install_command` is `headroom providers install antigravity` only when
  `installable` is true and the server runs in a managed installation (a
  nonempty `HEADROOM_INSTALL_ROOT` in its environment). Otherwise it is `null`.

Everything describes the server's own computer and environment, not the
client's. The lookup only reads the disk and is bounded by the request's
deadline: if it does not finish in time, Antigravity's `cli` is `null` too, and
a PUT still reports the change it made. No route installs, updates, or removes
the tool.

ChatGPT (`Codex`) meters follow the windows returned by OpenAI. A weekly-only
allowance produces one `weekly` bucket; an absent five-hour window does not
produce a `session` bucket. A reported window with zero usage remains visible.
A literal 2,592,000-second window is a 30-day meter (`monthly`). Named limits
use `session_`, `weekly_` or `monthly_` and the normalized metered feature
(falling back to the limit name). The separate credit balance is status-only.
Named limits and credits never replace the base weekly allowance.

Claude meters follow the windows returned by Anthropic in the same way: a plan
with no five-hour limit reports `weekly` and any `weekly_*` meters without a
`session` bucket. Claude's `subtitle` is the plan name Anthropic's profile
reports for the current sign-in, for example `Ultra`. The server reads that
profile only alongside banked-reset status; without a reported plan name, the
subtitle is the plan saved in the credentials file. The same label appears in
`usage_details.plan`. Extra spend and cap appear as USD minor units only when
the corresponding `spend` amounts, currency and exponent confirm the units of
the legacy extra usage fields.

Successful ChatGPT (`Codex`) usage entries include read-only
`rate_limit_reset_credits` metadata when the upstream response reports a valid
banked-reset count. It contains `available_count` and a nullable, opaque
`account_fingerprint` that binds a confirmed action to the observed account
without exposing the provider account ID. The field is `null` when the count is
unknown or on provider errors. The additive `usable_now` field is `null` for
Codex; its weekly eligibility floor is 90%. This is Headroom's conservative
near-the-limit policy, not the OpenAI API minimum. [OpenAI's published rules](https://help.openai.com/en/articles/20001498-how-resets-work-in-codex)
allow manual use when a covered allowance has less than 80% remaining; a reset
counts only when it restores a qualifying allowance. OpenAI can still refuse a
submitted request; the server does not retry.

The reset response contains `outcome`: `reset`, `already_redeemed`,
`nothing_to_reset`, or `no_credit`. Reset submission is a single attempt: no
automatic or manual retry, upload replay, redirect, or transport fallback. The
desktop saves its request ID before sending through the selected local, HTTP(S),
or SSH transport and keeps spending blocked across restarts. Only a successful
weekly reading below 90% releases that account's lock; readings at 90–94.99% do
not. The options remain available for information while spending is blocked.
Another explicit reset can become eligible when weekly usage later reaches 90%
and a banked reset is available.

Reset requests reject browser-origin headers and require JSON, the configured
bearer authentication (or the trusted SSH peer), a fresh weekly reading of at
least 90%, a positive credit count, and the same account fingerprint for
eligibility and consumption. The fingerprint is checked against current
credentials immediately before every provider request. Repeated request IDs return
the recorded result or an error without another OpenAI reset request. The server
remembers attempted IDs for its process lifetime; the saved desktop receipt and
upstream UUID retain their protection across server restarts. Every submitted
attempt blocks further new requests in that process until the same account's
usage below 90% has been observed, including while a successful reset propagates.

After submission, the server waits three seconds and performs one read-only OpenAI
usage fetch. The desktop checks the usage cache after 5, 12, and 25 seconds while
waiting, then continues normal polling. These reads never resubmit a reset.

### Claude banked resets

Anthropic's banked-reset status, profile, and consumption endpoints are
undocumented. One `GET /api/oauth/usage?cedar_ember=1` returns the ordinary
windows and the reset-status block, so each ordinary poll makes one usage
request. Successful usage may include the same `rate_limit_reset_credits`
object, with `available_count`, nullable `account_fingerprint`, boolean
`usable_now`, and `kinds`. Available counts sum unpaused grants with remaining
resets. `usable_now` additionally requires eligibility, no active cooldown, and a
usable next grant. Claude always reports `kinds` as an array (empty when nothing
is available); Codex reports `kinds: null`. Each entry contains `id`, `label`,
`available_count`, `usable_now`, `refills`, `gives_back_weekly`, nullable
`expires_at`, and nullable `next`, ordered `session`, `weekly`, `fable`, `full`,
and lists only kinds with resets available. Grant kinds mirror Anthropic's
client: a grant whose `gives_back_weekly` is true is `fable`; otherwise a
recognized reported `type` (`session`, `weekly`, `full`); otherwise, including an
unrecognized type or no type, it is derived from the known limit keys in
`clears` (`five_hour` only is `session`, other known keys without `five_hour` are
`weekly`, otherwise `full`, so an empty list is `full`). `next` is `null` when
the kind would refuse, otherwise the upstream grant a kind redemption would spend
now, with its `label` (control characters replaced by spaces, trimmed, at most
160 characters) and RFC 3339 UTC `expires_at`. `refills` is the union of mapped
`clears` in the order `session`, `weekly`, `weekly_opus`, `weekly_sonnet`,
`weekly_fable`; other keys are ignored. Valid status with no available grants
reports zero available resets and `usable_now: false`, retaining the verified
account fingerprint so the desktop can reconcile a pending receipt. Absent or
malformed status and provider usage errors report null metadata. A malformed or
duplicate grant, a non-string `type`, or an inconsistent next-grant reference
makes the entire status unknown; a partial count or inferred refusal cannot
release a pending reset. An unrecognized grant type still counts toward
`available_count` at both levels but is never selected and never makes a kind
usable. Profile lookup failure leaves the count visible but the fingerprint
null, which prevents consumption and account-bound receipt release. Account and
organization UUIDs never appear in API JSON.

If a token's account rejects the parameter with `400`, or `403` without
`user:profile`, the same fetch retries once with the plain URL and remembers the
rejection for that token for 30 minutes; later polls use the plain URL and reset
status follows the no-parsable-block rule. `401` and `429` are not retried.
Failed usage does not read status. A status-less response retains last-good
metadata for at most 15 minutes. Profiles are fetched for valid banked status,
including zero available counts, and cached by access token. This preserves
account binding after a server restart without reusing another token's identity.

The Claude reset route applies the same JSON size/shape, confirmation, UUID,
fingerprint, browser-header, authentication, shared in-flight lock, and deadline
guards as Codex, and accepts an optional `kind` (`^[a-z0-9_]{1,32}$`); any other
extra key is rejected. With `kind`, the request redeems exactly that kind, which
must be listed with `available_count > 0` and `usable_now: true`. Without
`kind`, at most one kind may have resets available; otherwise the route returns
`409` with
`This account has more than one kind of banked reset. Update Headroom to choose which one to use.`
Ineligible new requests return `409` with
`fresh eligible Claude usage is required`. Immediately before submission, the
provider checks fresh credentials, the token-bound profile identity, and a fresh
status GET, then selects a counted, usable grant of the requested kind whose time
window is open (upstream `next_grant_id` when it is a candidate, otherwise the
first candidate); an unrecognized grant is never selected. Without `kind`, an
unrecognized `next_grant_id` grant is refused. Claude outcomes are `reset`, `already_redeemed`,
`nothing_to_reset`, or `unavailable`; Codex retains its existing outcomes
including `no_credit`.
Successful outcomes return `200`; uncertain or unavailable submissions return
`502` without retry. Invalid JSON/confirmation/identity fields return `400`,
browser headers `403`, and non-JSON content `415`, as on the Codex route.

Claude attempts are saved in an owner-only journal under
`<default config directory>/claude-reset-state/attempts.json`, alongside the
default TLS directory. The directory is independent of `--config`, address,
bearer token, and installation generation. It retains every UUID and only an
account fingerprint, the final pre-submission available count, phase, and any
known terminal outcome; provider account IDs and credentials are never stored.
There are at most 1024 attempts without eviction; a full journal blocks new IDs.
A repeated successful ID returns `already_redeemed`; uncertain IDs are never
resent, including after a server restart.

One cross-process lock spans the final fresh status GET, a synced pending
journal commit, the single upstream attempt, and its terminal journal commit.
New IDs remain blocked until a fresh successful status GET for the same verified
account, made under that lock after the pending attempt, shows fewer available
resets than the **final server baseline** or `usable_now: false`. All outcomes,
including definitive non-consuming results, retain this protection until that
read. Cached bank metadata and ordinary usage `fetch_status.fetched_at` never
reconcile an attempt. One delayed read-only usage refresh is scheduled after an
attempt; its status read bypasses the pre-submission cache. Both HTTP and SSH
uploads are single-shot, non-rewindable, and never redirected or retried.

Successful usage can include optional
`rate_limit_reset_credits.reconciled_request_ids`, containing the current
account's durably resolved UUIDs (up to 1024): reconciled attempts and validated
requests proved not submitted. A rejection is recorded as `not_submitted` with
the request's fingerprint, an explicit zero baseline, and outcome `unavailable`.
It is inserted only when the UUID is absent under the same provider and
cross-process locks; an existing uncertain attempt is never replaced. Replaying
that UUID remains terminal and cannot submit a reset. Ambiguous responses never
create this evidence. The journal is revalidated on
every usage serialization, including cached snapshots. A desktop retires its
Claude receipt only when its provider, account fingerprint, and exact request
UUID match this evidence. This also lets a lagging desktop reconcile an older
request after later requests. Older servers or receipts without matching
evidence keep the desktop latch closed.

The journal directory is created exclusively once and serves as the durable
initialization marker. A missing/corrupt ledger in an existing directory, a
lock failure, or a write/sync failure disables new attempts and reconciliation
evidence. Each write first syncs a `write-in-progress` marker and leaves it in
place on failure; no process automatically repairs or discards uncertain state.
Deleting or rolling back **all** reset state is outside the server guarantee;
the desktop's separately saved pending receipt still prevents its own retry.
Direct provider construction with an empty `Options.ResetStateDir` disables
consumption rather than writing to the real user's home directory.

Initialization makes every ancestor directory durable before the journal can
permit submission. Unix syncs the entire ancestor chain on each initialization,
including retries after an earlier sync failure. Windows publishes each new
directory with a same-volume, non-replacing `MoveFileEx WRITE_THROUGH` rename;
sibling initialization locks and pending markers preserve an uncertain outcome
across processes and restarts. These markers are never automatically repaired.
This relies on the operating system's persistence primitives; tests use isolated
storage fixtures and do not simulate actual power loss or execute resets.

Never exercise either provider's consume method, reset HTTP route, or SSH reset
forwarding during tests or manual validation, even with a fake upstream. Their
skip-only safety tests are intentional, not TODOs.

### Automatic reset

The server can own one automatic reset authorization per provider. A desktop
arms it explicitly; the server evaluates it after every completed default
Claude or ChatGPT (`Codex`) poll and spends at most once. It decides only from a
reading fetched in the last two minutes, and the reading the shared reset path
then spends on must itself satisfy the same firing rule or the spend is refused.

- `PUT /api/v1/providers/{claude|codex}/reset/automatic` - arm with `{"confirmed": true, "account_fingerprint": "<64 lowercase hex>", "window_ends_at": "<RFC 3339>", "kinds": ["weekly", "fable"]}`. `kinds` is required for Claude (1-8 unique `^[a-z0-9_]{1,32}$` IDs) and forbidden for Codex. Arming never contacts the provider and never spends. An identical request while armed returns `200`; a different one returns `409`. Other refusals are `400` malformed, `404` provider not available, `409` ineligible reading or an automatic reset still in progress, and `503` unavailable state directory.
- `DELETE /api/v1/providers/{claude|codex}/reset/automatic` - cancel without a body, idempotent, returning `200` with the state object. A `canceled`/`user` event is recorded only when something was armed.

Both routes use the manual reset route's bearer authentication, browser-origin
rejection, and 1024-byte JSON body limit. SSH forwards exactly these two method
and path pairs for both providers, with an empty `DELETE` body.

State is additive on the default Claude and Codex usage rows as
`reset_automation`, and `null` for every other row, for extra Claude accounts,
and when the state directory is unavailable:

```json
{"armed": true, "armed_at": "2026-11-11T12:00:00Z",
 "window_ends_at": "2026-11-13T12:00:00Z", "kinds": ["weekly"],
 "account_fingerprint": "<64 lowercase hex>",
 "last_event": {"at": "2026-11-11T12:00:00Z", "event": "requested",
                "outcome": null, "reason": null, "kind": "weekly"}}
```

When not armed, `armed_at`, `window_ends_at`, `kinds`, and
`account_fingerprint` are `null`, and an ended window is never reported as
armed. `last_event.event` is `requested`, `completed`, `failed`, or `canceled`;
completed outcomes are `reset`, `already_redeemed`, `nothing_to_reset`,
`no_credit`, or `unavailable`; failure reasons are `outcome_unknown`, `refused`,
or `state_unavailable`; cancel reasons are `user`, `manual_reset`,
`window_ended`, `identity_changed`, `kind_unavailable`, `no_trigger`,
`below_floor`, or `no_credits`. A confirmed manual reset cancels the provider's
stored authorization with `manual_reset` before it runs; a cancel failure is
logged and never blocks that manual reset.

One JSON file, `authorizations.json`, lives in the owner-only
`<default config directory>/reset-automation/` directory beside the Claude reset
journal, with a stable sibling cross-process lock around every read-modify-write.
It stores only the account fingerprint, arming time, weekly window end, and
allowed kinds: no provider account ID, token, or grant identifier. Every
evaluation re-reads it. A damaged or unknown-version file reports disarmed
state, never fires, refuses new arming with `503`, and is never rewritten or
deleted.

Arming requires a successful cached reading whose fingerprint matches, an
available banked reset, and a future `weekly` reset equal to `window_ends_at`.
Codex additionally requires weekly usage of at least 90%. Claude requires every
requested kind to be listed with resets available, at least one requested kind
to apply to a reported meter, and session or weekly usage of at least 90%,
top-level `usable_now: true`, or a listed usable kind.

Evaluation is pure and asynchronous after a completed poll, never while the
provider fetch lock is held. It cancels when the window ends, the fingerprint or
weekly window changes, a saved kind is unavailable, no saved kind applies, the
Codex weekly floor is no longer met, or no credits remain. At a full percent
meter it fires the first applicable saved kind that is usable now, preferring
kinds whose `refills` name that meter (fewer names first) and putting weekly
give-backs last. Only a real session window is treated as a session limit.
Firing disarms and records `requested` under the
lock before spending; the spend uses the same single cross-provider gate,
eligibility check, consume call, and delayed refresh as a manual reset. The
authorization is gone whatever happens next, so nothing is ever retried.

Each usage entry includes additive `provider_type` (`Claude`, `Codex`, `Cursor`,
`Grok`, `OpenCodeGo`, `MuseCode`, `Antigravity`, or `Muse`) and `account` (`null`, or `{"id", "label"}` for an extra
Claude account). Each usage entry also includes an always-present `auth` object: `state`
(`signed_in`, `signed_out`, or `expired`), nullable `{kind, name}` `source`,
nullable `sign_in_command` and `sign_in_url`, `accepts_browser_credentials`, and
an array `checked` (up to 12 `{kind, name, status}` entries). Only Cursor and Muse
accept browser credentials. Cursor, Claude, and Muse populate `checked`; source kinds include
`cli`, `app`, `browser`, `desktop`, and `keychain`. Claude lists examined sources
in discovery order through the selected source, with status `signed_in`,
`signed_out`, `locked`, `unreadable`, or `expired`. A signed-in credential can
coexist with a network or upstream error. Existing fields remain unchanged; Cursor's
`needs_reauth` is true when signed out or expired, and `reauth_command` mirrors
its sign-in command.

Each entry also includes `account_presence`: `present` when Headroom found an
account for that row, `absent` when it did not. A row is present when it is an
extra Claude account, when this server has seen it present before, or when the
current reading proves an account: `auth.state` is `signed_in` or `expired`,
`auth.source` is set, or a `checked` entry is `signed_in`, `expired`, or
`encrypted`. The `locked`, `unreadable`, and `signed_out` statuses prove
nothing. Rows are never omitted and every enabled provider keeps polling, so a
new sign-in is noticed without a restart. Clients show only `present` rows, so
a provider that had an account and lost its sign-in keeps its reconnect card.
The memory is one owner-only file,
`<default config directory>/provider-presence/seen.json`, independent of
`--config`; it holds only row keys and first-seen times, and deleting it resets
the memory. In `GET /api/v1/health`, each `providers[]` entry carries the same
`account_presence`, and top-level `status` becomes `degraded` only when a
failing provider is not `absent`. An entry that has not been polled yet reports
`present`.

Usage reads remain cache-only. Providers run independently, with at most one
fetch per provider and a 30-second service deadline for background attempts.
Read-only usage network failures and HTTP 408/5xx retry after 10, 20, and 40
seconds (capped by the configured polling interval), then resume normal cadence.
A successful attempt resets that recovery episode; requesting refresh does not.
HTTP 429 deadlines apply to scheduled, explicit, and synchronous fetches. Valid
`Retry-After` seconds/dates are never shortened for the same credential;
otherwise backoff starts at the larger of the configured interval or 60 seconds
and doubles up to the larger of that interval or five minutes. For adaptive
providers such as Claude, repeated upstream HTTP 401/403 responses back off
exponentially up to fifteen minutes (or the provider's maximum spacing) on
scheduled polls while still allowing manual refresh once past spacing; OAuth
refresh, missing credential, parsing, and trust failures keep normal cadence and
do not receive accelerated retries.

Claude's usage endpoint accepts roughly one request per two minutes per token,
and other clients spend the same budget. Claude starts at least three minutes
apart, doubles that spacing on each usage 429 up to fifteen minutes, and steps it
back by a quarter after four successful usage responses. Repeating readings also
slow scheduled polls by one and a half times up to ten minutes; a changed
reading, a failed attempt, or any percent meter at 90% or more restores normal
cadence. Every fetch path honors the learned spacing; transport failures with no
response keep the normal transient retry. A 429 without a usable `Retry-After`
uses the new spacing as its cooldown, while a future `Retry-After` is honored.
While waiting on a rate-limit cooldown or HTTP auth backoff, Claude checks again
when it detects changed credentials on disk (or in macOS Keychain during an
explicit refresh or once a minute during a longer cooldown), at most once every
15 seconds; returning to an already rate-limited credential still honors its
`Retry-After`.
Diagnostics keep `retry_after` as the upstream header and report the real
`next_attempt_at`, `cooldown_until`, and `cooldown_source`.

Claude requests identify as `claude-cli/<version> (external, cli)`. When
`~/.local/bin/claude` resolves to a newer numeric version, that installed
version is used without reading or executing the file; otherwise the pinned
`2.1.306` identity is sent so banked-reset data stays available.

Claude's optional profile GET shares the provider cooldown. A profile 429
preserves successful usage and authentication while scheduling the next attempt
after the cooldown. Failed profile discovery also backs off from one to five
minutes within the same credential context.

Polled entries optionally include `fetch_status`: `fetched_at` is the actual
attempt-completion UTC RFC3339Nano timestamp; `failure_kind` is `null` on success
or `transient`, `rate_limited`, `auth`, or `other` on failure. `credential_epoch`
is a nullable, opaque process-secret HMAC identity for the credential/account/source
used by that attempt, changing on credential rotation or server restart. Unknown
or mixed credential contexts use `null`; clients must not associate older meters
with them. Failure responses still have `is_success: false`, empty `buckets`, and
null `rate_limit_reset_credits`.

`resets_at` stays fixed for a window. When a successful reading for the same
row, `credential_epoch`, and meter reports a reset within a minute of the
previous one, the server keeps the previous time; a larger change is a new
window. Clients can therefore compare `resets_at` exactly. A `null` epoch never
inherits an older reset.

`fetch_status.diagnostics` optionally describes the last attempt: nullable
`operation` (`usage`, `reset_status`, `profile`), `http_status`, `retry_after`,
`cooldown_until`, and `cooldown_source` (`retry_after`, `backoff`), plus
`next_attempt_at`. Times are UTC RFC3339Nano. Auxiliary throttling can appear
here while `failure_kind` remains null and `is_success` stays true. Older clients
may ignore this additive object. No URL, response body, account identifier,
credential, or raw Retry-After header is included.

The server records one `provider fetch` event per actual attempt, with PID,
provider, `usage_success`, outcome, and this bounded scheduling metadata. It
does not log cache reads as new provider attempts. On a current-user systemd
installation, inspect these events with `journalctl --user -u headroom.service`;
desktop Diagnostics shows the same safe attempt metadata and includes version,
PID, and selected connection mode in copied logs.

When `auth_token` or `USAGE_AUTH_TOKEN` is set, public HTTP endpoints other than
the TLS proof endpoint require
`Authorization: Bearer <token>`. The protected SSH socket authenticates the local
OS account and supplies that token internally; an SSH client does not need it.

## Read-only usage details

The canonical API contract is in `internal/usage/details.go` and `types.go`.
Each usage entry includes nullable, additive `usage_details`, independent of
percent meters and reset actions. Its sections are:

- `plan`: reported plan label, unlimited status, and scope.
- `quotas`: metadata linked to real meters by `bucket_id`, including reported
  availability and plan context.
- `finances`: separate monetary ledger items with their own reported periods,
  included usage, prepaid balance, extra-spend cap, and enabled/top-up status.
- `credit_grants`: individual grants with reported amounts, product restrictions,
  expiry, and scope. Restricted grants are never combined with prepaid balance.
- `reset_inventory`: reported count, nullable currently valid count, and validity/
  expiry windows. This is inventory, not permission to redeem a reset.
- `product_usage`: provider-reported percentage breakdown, optionally linked by
  `parent_bucket_id`. These are not independent quotas and must not be summed
  into a new usage meter.
- `credits` (omitted when absent): non-monetary provider credit balances (such
  as ChatGPT/Codex credits and Antigravity AI credits) with `unit`, `label`,
  `remaining`, `unlimited`, `limit_reached`, and optional `detail_text`, kept
  separate from monetary `finances`.

Sections (each quota row for `quotas`) carry `state`: `ok`, `stale`, `unknown`,
or `unsupported`, plus nullable `observed_at`. Stale data retains its original
observation time; unknown and unsupported do not mean zero. Unknown sections,
lists, and optional values are `null`; a known empty list is `[]`, and an
explicit zero remains zero. Monetary `*_minor` fields are exact integer minor
units with a reported currency (`USD` in these adapters), not provider credits
or a conversion from credit percentages. Individual grant expiry and unknown
scope remain separate rather than being inferred or collapsed into a total.

Scope describes only its containing row. `kind` is `unknown`, `personal`, or
`team`; nullable `shared_pool` records only explicit provider-reported pool
context. Matching percentages, labels, or `isUnifiedBillingUser` do not prove
that Cursor Grok Bot and standalone Grok share an account or allowance. Without
that proof they remain unknown or separate, never joined across providers.

Buckets also include nullable `measurement`. `percent` explicitly identifies a
percent meter; `status` identifies a status-only row. Missing/null preserves
older clients' bucket heuristics. Clients must suppress percentage bars and
pace for `status` or an unrecognized explicit measurement, rather than infer a
percentage from numeric `utilization`. That numeric field remains for legacy
compatibility. Provider keys, stable bucket IDs (including `weekly_grok_bot`),
`current`/`weekly` headers, authentication, and error contracts are unchanged:
`is_success` follows `error == null`, errors have empty `buckets`, and failed
ordinary usage has `usage_details: null`.

### Cursor and Grok selection

Cursor uses authoritative current weekly usage when its credential context is
known to use weekly allowances. Source timestamps accept checked numeric epoch
milliseconds (including numeric strings) or RFC3339 timestamps; API times are
normalized to UTC. Older monthly and request-based mappings remain available for
legacy accounts and payloads. Once weekly usage is known, a failed or missing
current-period reading must not fall back to a stale monthly zero; it reports
unavailable usage instead. Clients may retain a labelled stale reading only
under their existing credential-bound stale-data policy.

Grok's credit-based primary allowance is weekly. Optional plain monetary billing
is a separate ledger with its own reported period; historical spend is never
guessed into the active week. Optional enrichment uses bounded requests and
credential/context-scoped caches, normally refreshed five minutes apart with
last-good observations retained for at most 15 minutes. Failed enrichment can
leave details stale or unknown without failing ordinary usage or changing auth.
This does not make Cursor's authoritative weekly reading optional once that
context is known.

Grok reset inventory is strictly read-only: count, validity, and expiry only.
It never populates `rate_limit_reset_credits`, exposes a redemption action, or
stores or logs redemption handle IDs. Read-only inventory decoder/status tests
are allowed. Consume methods, HTTP reset routes, and SSH reset forwarding remain
forbidden to execute even against fakes, and live provider test flags must never
be enabled for validation. These details introduce no banking or billing
mutations and no authentication-flow changes.

## Usage history and warnings

The server evaluates warnings and reminders after each completed poll. Reading
the usage API has no effect on those decisions. Both usage endpoints can include
these additional fields.

- A percent meter's `warning_level` ranges from 0 (Normal) to 3 (Critical).
- A meter's `history` contains `start`, `end` and up to 48 `points` for the
  current window. Each point is a pair of Unix seconds and percent used.
  Window times also use Unix seconds. Failed readings add no points. History
  appears after two observations. Given three or more points over at least ten
  minutes, `run_out_at` estimates when the average rate since the first point
  would exhaust the allowance. It stays null if usage is flat or falling, the
  allowance is exhausted, or the projection reaches or passes the reset.
- A row's `usage_events` holds up to 24 recent decisions in order. Each has an
  `id` and `kind`. Clients can remember the last ID per row and ignore earlier
  events. A null list means the latest decision is pending. An empty list is
  a valid baseline. Older servers omit the field. Delivery and acknowledgement
  remain local to each client.

Headroom saves percentages, timestamps, counts, and reminder state under
`usage-activity/activity.json` in the default Headroom configuration directory,
even with an explicit server configuration. Storage is capped at 2 MiB and 32
rows with up to 12 meters each. Inactive rows age out after 35 days on a later
poll. Keys hash the provider row and the upstream account identity when
available. Providers without a stable account identifier use the row, and a
change of credential epoch within the running process clears its history.
No credentials, raw account IDs, or redemption handles are saved with the series.
If the file cannot be saved, the server continues in memory and retries on the
next observation. A newer schema is left untouched.

See [local event hooks](../docs/cli.md#local-event-hooks) to run a program
on the server machine when an event occurs.

## Configuration

Config is applied in this order: defaults, YAML, environment variables, then CLI flags.

Default config path:

- Windows: `%APPDATA%\Headroom\config.yaml`
- Unix (including Linux/macOS): `${XDG_CONFIG_HOME:-$HOME/.config}/headroom/config.yaml`

When the new Unix directory is absent, the server renames the real legacy
`claude-usage-widget` directory to `headroom`, preserving all files and modes,
then leaves a relative compatibility symlink at the legacy path. Existing units,
environment-file references, and older server generations keep working. If both
paths are real directories (for example, the desktop already created `headroom`
for `settings.json`), the server merges legacy entries in name order without
replacing existing entries, preserving file modes. An empty legacy directory is
replaced by the same relative symlink. Conflicts leave the legacy directory and
conflicting entries intact with one warning listing their names; the new config
still takes precedence. An entry rename failure stops the merge with a warning;
a link failure leaves the moved files in the new folder and logs a warning. This
also applies to `--config` or `USAGE_CONFIG` paths directly in either directory;
unrelated explicit paths and user-managed legacy symlinks are left untouched.
Windows default-path startup copies the legacy
`%APPDATA%\ClaudeUsageWidget\config.yaml` without overwriting an existing new
config and uses the new file from then on, leaving the legacy file and desktop
settings untouched; explicit Windows paths do not migrate. Migration failures
are logged and the loader falls back to the legacy config when available.

CLI flags:

- `--config <path>` - config YAML path.
- `--check-config` - validate startup configuration, print its absolute path, and exit without starting the server; incompatible with `--desktop-session` and `--ssh-stdio`.
- `--listen-addr <host:port>` - HTTP listen address.
- `--auth-token <token>` - bearer token.
- `--tls <auto|on|off>` - default `auto` enables TLS for non-loopback binds.
- `--tls-cert-file <path>` and `--tls-key-file <path>` - optional paired PEM files.
- `--poll-interval <duration>` - Go duration such as `30s`, `1m`, or `5m`.
- `--ssh-access` - opt in to the private per-account SSH socket on Linux/WSL;
  disabled by default and incompatible with `--desktop-session`.
- `--ssh-stdio` - run the restricted one-request SSH receiver. Must be used
  alone; it connects to the running server without loading provider configuration
  or creating a second poller.
- `--desktop-session` - reserved for the bundled Headroom child process; requires
  a numeric loopback bind and a bounded private stdin handshake. It uses a fresh
  in-memory TLS identity and session bearer token instead of the configured
  token, and publishes only the public certificate and listener identity on
  stdout. It has no YAML or environment equivalent. Standalone services should
  omit this flag and retain their normal HTTP/reverse-proxy configuration.

Environment variables:

- `USAGE_CONFIG` - config YAML path.
- `USAGE_LISTEN_ADDR` - HTTP listen address.
- `USAGE_AUTH_TOKEN` - bearer token.
- `USAGE_TLS`, `USAGE_TLS_CERT_FILE`, `USAGE_TLS_KEY_FILE` - TLS settings.
- `USAGE_POLL_INTERVAL` - Go duration.
- `USAGE_SSH_ACCESS` - boolean enabling the Linux/WSL SSH socket.
- `USAGE_PROVIDER_<NAME>_ENABLED` - boolean provider toggle, for example `USAGE_PROVIDER_CODEX_ENABLED=true`. Antigravity is off until `USAGE_PROVIDER_ANTIGRAVITY_ENABLED=true`, and Muse until `USAGE_PROVIDER_MUSE_ENABLED=true`.
- `USAGE_PROVIDER_<NAME>_CREDENTIALS_PATH` - provider credential path, for example `USAGE_PROVIDER_GROK_CREDENTIALS_PATH=/var/lib/usage-server/grok-auth.json` or `USAGE_PROVIDER_OPENCODEGO_CREDENTIALS_PATH=/var/lib/usage-server/opencode-go.json`.
- `USAGE_PROVIDER_CURSOR_BROWSER_CREDENTIALS`, `USAGE_PROVIDER_MUSE_BROWSER_CREDENTIALS` - boolean; each defaults to true.

YAML keys:

```yaml
listen_addr: 127.0.0.1:7823
auth_token: ""
tls: auto
tls_cert_file: ""
tls_key_file: ""
poll_interval: 60s
ssh_access: false
providers:
  claude:
    enabled: true
    # credentials_path: ~/.claude/.credentials.json  # optional; reads only this file
    # Optional extra Claude accounts (YAML only; `headroom accounts add` writes these):
    # accounts:
    #   - id: work                                 # required, ^[a-z0-9][a-z0-9_-]{0,31}$
    #     label: Work                              # optional, default = id (1-32 chars)
    #     config_dir: ~/.claude-work               # required, absolute or ~/
    #     # deprecated 3.5 spelling: credentials_path: ~/.claude-work/.credentials.json
    #     enabled: true                            # optional, default true
  codex:
    enabled: true
    credentials_path: ~/.codex/auth.json
  cursor:
    enabled: true
    credentials_path: ""
    browser_credentials: true
  grok:
    enabled: true
    credentials_path: ~/.grok/auth.json
  opencodego:
    enabled: true
    credentials_path: ""
  musecode:
    enabled: true
    credentials_path: ""          # optional Muse Code auth file
  antigravity:
    enabled: false                # opt-in; see "Muse Code and Antigravity"
  muse:
    enabled: false                # opt-in; see "Muse"
    browser_credentials: true
```

Every provider except Antigravity and Muse is enabled by default and discovers credentials
automatically when no path is set. Claude checks, in order: Claude Code's macOS Keychain item
(macOS only), `~/.claude/.credentials.json`, the same file in the WSL home (native
Windows only), then OpenCode's `auth.json`. An explicit Claude `credentials_path`
reads only that file. For OpenCode Go, `credentials_path` may point at either the
OpenCode SQLite database or an `auth.json`-format file; an empty path uses
discovery. Use [`headroom providers list`](../docs/cli.md#providers) to see
the effective config, and `headroom providers disable <id>` or
`headroom providers enable <id>` to change it. The provider API can instead make
the change on a running server. An environment override locks that provider's
setting against both CLI and API edits. If the server cannot save its config,
the API refuses the change and leaves runtime state alone; if it cannot
read the config, it answers `config_unreadable` and changes nothing. If options used to
construct a provider have changed since its client was built, the API refuses
to turn it on with `restart_required`; restart the server first. An armed
automatic reset (or a spend still in progress) blocks disabling Claude or
ChatGPT; the API also refuses if it cannot verify the authorization state.
You can also disable unwanted
providers with `enabled: false` or
`USAGE_PROVIDER_<NAME>_ENABLED=false`. The API name `Codex` is intentionally
retained while Headroom displays it as ChatGPT. Muse Code and Antigravity run
your own CLIs instead of reading credentials; Antigravity is
[opt-in](#muse-code-and-antigravity). [Muse](#muse) (muse.ai) is also opt-in and
uses a browser sign-in.

`GET /api/v1/usage` lists provider rows in a fixed order: `Claude`, `Codex`,
`Cursor`, `Grok`, `OpenCodeGo`, `MuseCode`, then `Antigravity` and `Muse` when
enabled, followed by extra Claude account rows. A disabled provider has no row,
so `Muse` is index 6 with the default providers and index 7 once Antigravity is
enabled too.

Clients show only providers that have an account. An enabled provider without
one keeps polling locally so a new sign-in is noticed, and still appears in the
API with `account_presence` `absent`.

On macOS, Claude Code keeps its sign-in in the login Keychain. Headroom reads it
with `/usr/bin/security` and never writes, deletes, or unlocks Keychain items. If
the Keychain is locked, Headroom uses the next credential source; with none, the
card says the Keychain is locked. Claude Code refreshes Keychain sign-ins itself,
so when the short-lived access token runs out while Claude Code is idle, the card
says the sign-in expired. Use Claude Code once, or run the sign-in command it
shows.

### Credential refresh

Headroom reuses the sign-ins your tools already have. When one runs out, it
refreshes the sign-in and saves the new tokens back to that tool's file, writing
through symlinks. It saves them only while the file still holds the sign-in it
refreshed, so a sign-in another tool wrote in the meantime wins. If saving fails,
Headroom retries briefly; if it still can't, the server logs `refreshed sign-in
could not be saved` and you may need to sign in again.

Before refreshing, Headroom checks that it can save the result. It never
refreshes a read-only file or folder, a file mounted on its own, a file with
other hard links, or, from native Windows, a file inside WSL (Windows can't lock
files there). It keeps using the current token until it expires, then shows the
sign-in as expired with the reason, and the server logs `credential refresh
refused` once. Use the tool named on the card, or give the server its own
sign-in as shown for [systemd](#raspberry-pi-systemd-sample) and [Docker](#docker).

Claude Code files are refreshed under Claude Code's own refresh lock
(`.oauth_refresh.lock` in the credentials directory, plus the legacy
`<directory>.lock`), so the two never refresh the same sign-in at once. The
ChatGPT and Grok CLIs share no lock, so Headroom refreshes their sign-ins only
after they expire: Codex sign-ins without a recorded expiry only when ChatGPT
rejects the token. An active CLI usually refreshes first; the overlap is reduced,
not eliminated, and one usage request can fail at expiry before the refresh.

### Multiple Claude accounts

To watch more than one Claude subscription, add each extra account with the
`headroom` CLI on the computer that runs the server, as the user that runs it.
For a WSL server, run it inside WSL.

```sh
headroom accounts add claude work --label Work
headroom accounts list
headroom accounts login claude work                # sign in again
headroom accounts set claude work --label "Work Team"
headroom accounts set claude work --disable        # or --enable
headroom accounts remove claude work
```

`add` checks the id, label, and resulting configuration first. It then runs
`claude auth login` with `CLAUDE_CONFIG_DIR` set to the account's own Claude Code
config directory: `~/.claude-<id>` (`%USERPROFILE%\.claude-<id>` on Windows), or
the directory given with `--config-dir`. If that directory already has a sign-in
Headroom can read, the login is skipped. Once the sign-in is readable, the
account is added to the configuration the running managed `headroom serve`
reads, or to the default config path when no managed server is running;
`--config PATH` selects another file. If a managed server is running but its
configuration file cannot be confirmed (for example, it is still starting),
pass `--config`. Nothing is written when a check or the sign-in fails. The file
is rewritten with its comments and settings kept, though spacing may be
normalized.

Configuration is read only at startup, so `add`, `set`, and `remove` restart the
server that reads the edited file when Headroom started it:

- When the current user's `headroom.service` runs the managed `headroom serve`,
  the command restarts the unit and waits for it to report ready.
- Otherwise, when the Headroom desktop app started its bundled server in Local
  mode, the command asks the desktop to restart it.

If the server fails to restart with the change, the change is undone and the
server is started again; a file edited again in the meantime is left as it is.
If the restart cannot begin, for example while an update is running, the
change stays saved and the command says what to do. For any other server, it
prints the step to take. `remove` deletes only the config entry and leaves the
account's Claude Code sign-in in place.

`login` signs an existing account in again with its exact `config_dir`. The
server reads the new sign-in on its next poll, so no restart is needed. In a
managed Headroom installation, a signed-out account's card shows
`headroom accounts login claude <id>` as its sign-in command; other deployments
show the equivalent `CLAUDE_CONFIG_DIR=... claude auth login` command.
`list --json` prints `config_path` and an `accounts` array with each account's
`id`, `label`, `enabled`, `config_dir`, and `sign_in` (`state`, `source_kind`,
`source_name`). An invalid configuration is reported without its contents; run
`headroom serve --check-config --config <path>` to see the full error.

The account appears as its own `Claude (Work)` card. If the account is later
signed out, the card says `Not signed in.` and shows the exact sign-in command
for that account. Extra accounts never fall back to `~/.claude`, WSL, or OpenCode
credentials, and they keep running when `providers.claude.enabled` is false.

On macOS, an extra account is read from its Claude Code Keychain item, then from
`<config_dir>/.credentials.json`. Claude Code names that Keychain item after the
exact `CLAUDE_CONFIG_DIR` value it received. `headroom accounts add` writes
`config_dir` with exactly the spelling it passed to Claude Code, so the names
match. When editing `config_dir` by hand, keep that spelling: if the exact item is
missing, Headroom tries only adding one slash or removing trailing slashes.
Headroom expands a leading `~` to the server user's home and keeps the rest as
written; file access uses the cleaned path. The card's sign-in command uses the
same spelling. The server ignores `CLAUDE_CONFIG_DIR` in its own environment; the
default account is always Claude Code's default sign-in.

Accounts live only in the YAML file (no environment variables or server flags);
`headroom accounts` edits that file. Each entry needs a stable `id`
(`^[a-z0-9][a-z0-9_-]{0,31}$`), an optional `label` (1–32 Unicode characters
after trim, no control characters; defaults to `id`), a required `config_dir`
(absolute, or starting with `~`, `~/`, or `~\`), and an optional `enabled`
(default true). At most eight accounts. These fail startup with
`config: invalid`: accounts under another provider, duplicate ids or
case-insensitive labels (including disabled accounts), and two enabled entries
that point at the same config directory or credentials file, including the
default Claude file while the default account is enabled. File access and
uniqueness checks use cleaned paths. Symlinked directories and symlinks or hard
links to the same existing credentials file count as duplicates; a missing
directory or file is valid configuration.
For compatibility, an extra account that sets only
`credentials_path: <dir>/.credentials.json` (the 3.5 spelling) loads as
`config_dir: <dir>` with a deprecation warning; write `config_dir` instead.

In `GET /api/v1/usage`, account rows follow all default rows and carry
`provider_type` `Claude` and `account` `{"id":"work","label":"Work"}`. Request one
row with the URL-encoded name, for example `/api/v1/usage/Claude%20(Work)`.
Renaming a label keeps the card's desktop position and tray choice, which follow
the `id`, but changes that URL. Stream Deck keys target an account by its `id` in
the key's Account ID setting. Extra accounts show their banked-reset count
read-only; banked resets can be redeemed only from the default account.

### Other provider discovery

Codex can also discover `CODEX_HOME/auth.json`, `~/.codex/auth.json`, Windows WSL
auth, and OpenCode auth. Cursor discovery works on every bind, including
off-loopback. Its priority is cursor-agent `auth.json`, Cursor app `state.vscdb`,
server-side Firefox, then memory-only desktop cookies or API access tokens. An explicit Cursor credential
path replaces only CLI-file discovery. On WSL it also checks Windows profiles
(preferring `$USER`, respecting the automount root in `/etc/wsl.conf`); native
Windows checks WSL homes without running Windows executables. Cross-kernel
source names include `(Windows)` or `(WSL)`.

Current Cursor apps encrypt the sign-in they keep in `state.vscdb`. A native
Windows server decrypts it with the current user's Windows data protection key.
Elsewhere, including WSL reading Windows profiles, and whenever decryption fails,
`checked` reports the app as `encrypted` and discovery continues with the next
source.

Firefox profiles are searched default-first. Chrome, Edge, Brave, and Chromium
are detected but their cookies are never decrypted; `checked` can report
`encrypted`, `locked`, `unreadable`, `signed_out`, or `expired`. Set
`providers.cursor.browser_credentials: false` to skip server-side browsers.
Working credentials remain active until rejected or a higher-priority file
changes. Rejected credentials are remembered in memory and fallbacks are tried
within the same fetch; JWT expiration is checked before HTTP requests. Browser
databases are read through private, disposable SQLite snapshots including WAL
files. No pushed credential is persisted.

Headroom never sends browser credentials to remote plain HTTP. Grok weekly usage
primarily uses the authenticated CLI billing endpoint with `~/.grok/auth.json`
or Windows WSL auth; the memory-only browser `sso` cookie is an optional fallback
when CLI weekly data is unavailable.

OpenCode Go reads the OpenCode CLI's sign-in on the server's computer and never
writes, refreshes, or rotates it. It looks in `$XDG_DATA_HOME/opencode` (default
`~/.local/share/opencode`), where `$OPENCODE_DB` names the SQLite database
(default `opencode.db`; `:memory:` disables it), and in the other kernel's home
on Windows/WSL. Sign in with `opencode auth login` and choose OpenCode Go,
OpenCode's documented path; an `opencode console login` sign-in in the same
database also works. When both exist, Headroom uses the API key. When a sign-in
isn't usable, the card says so and names the command that fixes it:
`opencode auth login` when nothing is found or a console sign-in belongs to
another OpenCode server, and `opencode console switch` when the console sign-in
has no active workspace. An unreadable store shows a retry message.

An empty `providers.opencodego.credentials_path` uses discovery; a path may name
either an `auth.json`-format file or the SQLite database (told apart by the file
header), and a database without an OpenCode Go key falls back to its console
sign-in. Live databases are read read-only or from a
disposable snapshot. For a service or container, point it at a small file
holding only the key, as shown in the
[systemd sample](#raspberry-pi-systemd-sample). Exact rules, source names, and
sign-in status values are in the
[provider package reference](internal/providers/opencodego/doc.go).

### Muse Code and Antigravity

These two providers never open, refresh, or send a sign-in token and call no
provider API. Each poll runs your own installed CLI on the server's computer
(or, for Antigravity when you have none, Headroom's private copy of it) with
fixed arguments, without a terminal, and reads the usage it prints. A run
is killed with its child processes when it times out, runs start at least five
minutes apart, and a failed run is not retried within seconds. CLI error output
is never logged or returned. Neither provider has a browser-credential push,
credential route, provider-specific SSH forward other than the shared on/off
route, usage details, or resets.

**Muse Code** (`MuseCode` in the API, `musecode` in configuration) is enabled by
default. Meta's Model API Terms (section 3.2) limit the Muse Code subscription
credential to the coding harness, so Headroom runs `muse usage --json` instead
of calling an API. That command arrived in Muse Code CLI 1.4.13 and runs no
model turn. Muse Code is Meta's `muse` coding CLI; muse.ai is a different
product with its own opt-in provider, [Muse](#muse).

- The auth file is `providers.musecode.credentials_path`, then `$MUSE_AUTH_PATH`,
  then `$XDG_CONFIG_HOME/muse/auth.json`, then `~/.config/muse/auth.json`, also
  on Windows. Headroom reads only its schema version and the recorded sign-in
  mechanism, storage, and email, never a token.
- The CLI runs only when that file records a browser sign-in. Without the file,
  the provider is signed out and nothing runs. An API-key sign-in reports
  "no subscription allowance" and nothing runs.
- The binary is `$MUSE_INSTALL_DIR/muse`, then `~/.local/bin/muse`, then `PATH`;
  on Windows, `%LOCALAPPDATA%\Programs\muse\muse.cmd`, then `PATH`.
- The child gets the server's environment without Headroom's bearer tokens
  (`USAGE_AUTH_TOKEN`, `HEADROOM_AUTH_TOKEN`, `HEADROOM_AUTH_TOKEN_FILE`) or
  `META_API_KEY` (which would switch the CLI to API-key billing), plus
  `MUSE_NO_AUTO_UPDATE=1`, `MUSE_LOGIN=0`, `MUSE_LAUNCHER_INSTALL=0`, and
  `NO_COLOR=1`. A configured `credentials_path` is passed as `MUSE_AUTH_PATH`.
  The run is bounded to 30 seconds.
- Meters are `session` (5-Hour) and `weekly`, and the plan tier is the subtitle.
  An idle five-hour window is left out rather than shown as 0%.
- The sign-in command is `muse`.

**Antigravity** (`Antigravity` in the API, `antigravity` in configuration) is
disabled by default. Enable it with:

```yaml
providers:
  antigravity:
    enabled: true
```

or `USAGE_PROVIDER_ANTIGRAVITY_ENABLED=true`. To enable it from the CLI, run
`headroom providers enable antigravity`.

Section 6 of Google's [Antigravity Terms](https://antigravity.google/terms)
permits running the unmodified CLI in headless mode, as Google's
[FAQ](https://antigravity.google/docs/faq) confirms. Headroom uses the CLI
as-is and never reads Antigravity credentials. Headroom does not redistribute
the CLI. When you install Headroom's copy, your computer downloads Google's
unmodified release from the manifest Google's own installer uses and checks
Google's SHA-512; the install neither modifies nor runs it.

- Each poll runs `agy usage --json` (CLI 1.5.22 or newer required), the official
  quota command that does not start a conversation,
  with `AGY_CLI_DISABLE_AUTO_UPDATE=true` and `NO_COLOR=1` added to the server's
  environment, without Headroom's bearer tokens (`USAGE_AUTH_TOKEN`,
  `HEADROOM_AUTH_TOKEN`, `HEADROOM_AUTH_TOKEN_FILE`). The run is bounded to 90
  seconds, because a cold start can take over a minute. `credentials_path` is ignored.
- The binary is your own `agy` when there is one: `~/.local/bin/agy`,
  `/opt/homebrew/bin/agy`, `/usr/local/bin/agy`, then `PATH`; on Windows,
  `%LOCALAPPDATA%\agy\bin\agy.exe`, then `PATH`. Headroom's private copy comes
  last, so your own always wins. With neither, the provider is signed out,
  reports `Antigravity CLI (agy) not found.`, and nothing runs. Both binaries
  are run the same way.
- Headroom's copy lives in `<root>/tools/antigravity/<platform>`, where
  `<platform>` is the directory's `cli.platform` and `<root>` is the first of
  an absolute `HEADROOM_INSTALL_ROOT`; `%LOCALAPPDATA%\Headroom` on Windows;
  `~/Library/Application Support/Headroom` on macOS; and elsewhere an absolute
  `$XDG_DATA_HOME/headroom`, then `~/.local/share/headroom`. Relative values
  are ignored.
- The server only reads the copy. It never downloads, updates, or removes
  anything. On the server's computer, as the user the server runs as,
  `headroom providers install antigravity` installs the copy and later updates
  it, `headroom providers uninstall antigravity` removes it, and
  `headroom providers login antigravity` signs it in. See the
  [CLI guide](../docs/cli.md#providers).
- The server ignores the copy, as if it were not installed, when another user
  could replace it. On Unix that means any folder from the filesystem root down
  to `<root>` is a symlink, is owned by someone other than root or the server's
  user, or is writable by its group or by others without being a root-owned
  sticky directory such as `/tmp`. Remove the write access with
  `chmod go-w <folder>`. Below `<root>`, the copy's folders and files must
  belong to the server's user and not be writable by anyone else. Windows
  applies the matching owner and access-list checks and refuses reparse points.
- Antigravity stays opt-in because enabling it runs `agy usage --json` every
  five to thirty minutes, and a failed sign-in can open a browser on Windows.
- On Unix, each run puts `open` and `xdg-open` commands that fail first on
  `PATH` and names one in `BROWSER`, so a failed silent sign-in can't open a
  browser on every poll. Windows has no such guard.
- Gemini meters are `session` and `weekly`. Claude and GPT models are
  `session_claude_gpt` and `weekly_claude_gpt`, and any other model group is
  `session_<slug>` and `weekly_<slug>`. Free and AI Plus plans report weekly
  meters only, and a quota Antigravity marks disabled is left out. An
  untouched window has no reset time until it starts.
- The sign-in command (`sign_in_command`) depends on which `agy` the server
  found:

  | `agy` found | `sign_in_command` |
  | --- | --- |
  | None | `null` |
  | Your own | `agy` |
  | Headroom's copy, managed installation | `headroom providers login antigravity` |
  | Headroom's copy, elsewhere | The copy's quoted path: `AGY_CLI_DISABLE_AUTO_UPDATE=true '<path>'` on Unix; on Windows the bare path, or `& '<path>'` when it needs quoting |

  A managed installation is a server with a nonempty `HEADROOM_INSTALL_ROOT` in
  its environment. On Unix the `AGY_CLI_DISABLE_AUTO_UPDATE=true` prefix is left
  off when the command would pass 200 characters.
- While Headroom's copy is in use, a signed-out row's error is
  `Not signed in to Antigravity. Run: ` followed by that command, and a copy too
  old for `usage` reports
  `Headroom's copy of agy is too old. Run: headroom providers install antigravity`.

Exact rules are in the provider package references for
[Muse Code](internal/providers/musecode/doc.go) and
[Antigravity](internal/providers/antigravity/doc.go).

### Muse

**Muse** (`Muse` in the API, `muse` in configuration) reads weekly usage for
[muse.ai](https://muse.ai), Meta's consumer personal agent. It is a different
product from Muse Code and is disabled by default. Enable it with:

```yaml
providers:
  muse:
    enabled: true
```

or `USAGE_PROVIDER_MUSE_ENABLED=true`. To enable it from the CLI, read the
notice below and run `headroom providers enable muse --accept-terms`.

> **Read this before enabling Muse.** muse.ai's [Terms](https://muse.ai/terms)
> (effective 2026-11-17) forbid reverse engineering and bulk scraping. Its
> [robots.txt](https://muse.ai/robots.txt) says "Collection of data on Muse
> through automated means is prohibited unless you have express written
> permission from Muse" and disallows `/`. muse.ai has no usage API, so
> Headroom makes the request the web app's Settings dialog makes, with your own
> browser sign-in, for your own account only. That request depends on how
> muse.ai's pages are built and can stop working after any muse.ai deploy. Read
> both pages as they stand today. If you enable this provider, you accept that
> risk.

- The only credential is muse.ai's `hatch_sess` cookie. No other muse.ai cookie
  is read or sent. The value goes only to `https://muse.ai` and is never logged,
  returned, or written to disk.
- Sign-in sources, in order: Firefox profiles on the server's computer,
  including Windows Firefox profiles when the server runs in WSL (named
  `Firefox (Windows)`), then a sign-in a desktop shared through
  `PUT /api/v1/providers/muse/credentials`. A shared sign-in is kept in memory
  only and is lost when the server restarts.
- Headroom ignores partitioned and first-party-isolated Firefox cookies. If
  different unexpired `hatch_sess` values for path `/` remain in a profile,
  Headroom reports it as `unreadable` and tries the next source without
  sending either value. Identical values are accepted.
- Chrome, Edge, Brave, and Chromium profiles are detected but their cookies are
  never decrypted; `checked` reports them as `encrypted`.
- `providers.muse.browser_credentials` (or
  `USAGE_PROVIDER_MUSE_BROWSER_CREDENTIALS`) defaults to true. Set it to false
  to skip browsers on the server and rely on a desktop's shared sign-in.
  `credentials_path` is ignored.
- A Windows desktop with **Share browser sign-ins with the server** enabled
  shares the sign-in from its own browsers over a bundled local server, verified
  HTTPS, or SSH; the route is on the SSH receiver's fixed list.
- Each reading first needs the ID of the page's `fetchSubscriptionAction` server
  action, which changes with each muse.ai release. Headroom loads
  `https://muse.ai/` with the cookie, then finds the ID in the page's public
  JavaScript chunks, fetched without any cookie. It then posts that action to
  `https://muse.ai/` with only the `hatch_sess` cookie. Requests carry a desktop
  browser `User-Agent` and never follow redirects.
- The ID is remembered in memory. When muse.ai stops accepting it, Headroom
  looks it up once more and retries once. If that fails, the row reports
  "muse.ai changed; Headroom could not find its usage request."
- After each reading, the next scheduled reading waits a random 30 to 60
  minutes, or the configured poll interval if it exceeds 60 minutes. Rate
  limits can make the wait longer. A look can read sooner if no reading is
  running, spacing and cooldown allow it, and at least five minutes have passed
  since the last attempt completed, even if it never connected. A scheduled or
  look reading repeats one transiently failed request after about one second
  (0.8 to 1.2 seconds), unless the server sends a valid `Retry-After`; Go's HTTP
  transport may replay a request on a reused connection outside that budget.
  Manual refreshes and shared sign-ins do not get the prompt retry. They can
  read sooner than the schedule but not within five minutes of a reading that
  connected to muse.ai, even if it timed out. A lookup downloads at most 24 MiB,
  and each request is bounded to 20 seconds, with a 90-second asynchronous fetch
  timeout.
- A sign-in muse.ai refuses is skipped and the next source is tried in the same
  reading. With none left, the row is `expired` if a sign-in existed, otherwise
  `signed_out`.
- Meters are `weekly` (a percentage; the reset time is your account's own, not a
  fixed weekday) and, only when the account has a top-up balance, a status-only
  `extra` meter labeled "Additional tokens". The plan tier is the subtitle.
- There is no sign-in command. `sign_in_url` is `https://muse.ai`: sign in there
  in Firefox on the server's computer, or in a browser on a Windows desktop that
  shares sign-ins.
- Muse has no usage details or resets.

Exact rules are in the [provider package reference](internal/providers/muse/doc.go).

## HTTPS identity and verification

TLS-enabled standalone servers accept both HTTP and HTTPS on the same port;
existing plain-HTTP clients keep working. Explicit cert/key files enable TLS
and must be supplied together; combining them with `tls: off` is invalid.
Without files, a self-signed RSA identity is saved in the migrated config base's
`headroom/tls/{cert.pem,key.pem}` (`Headroom\\tls` under `%APPDATA%` on Windows).
The directory is mode 0700 and the key is 0600. Certificates last 397 days and
are regenerated at startup if invalid or fewer than 30 days remain. In `auto`
mode an identity failure logs a warning and leaves HTTP available; `on` and
explicit files fail startup instead. The listening log records the leaf's
SHA-256 fingerprint. Desktop-session TLS and SSH sockets are unchanged.

The CLI first uses system certificate trust. With a token, an untrusted HTTPS
certificate can be verified using a fresh nonce and the token-keyed HMAC proof,
without sending the token. The proof binds the exact peer leaf certificate;
authenticated requests then use an in-memory pin with certificate verification
enabled. Rotation requires a new successful proof. An explicit HTTP URL with a
token requires a successful HTTPS upgrade on the same host and port. Update
older servers or use SSH. Never disable verification on authenticated clients merely
to accept a self-signed server.

## Authentication Safety

The server refuses to start when `listen_addr` is not loopback and the auth token is empty. Safe examples:

```bash
./usage-server --listen-addr 127.0.0.1:7823
USAGE_AUTH_TOKEN='replace-with-a-long-random-token' ./usage-server --listen-addr 0.0.0.0:7823
```

Do not place real provider credentials or bearer tokens in committed files. Prefer systemd environment files, Docker secrets, or Home Assistant `secrets.yaml` for tokens.

## Raspberry Pi Systemd Sample

This compatible sample keeps its existing paths: the binary is installed at
`/opt/claude-usage-widget/usage-server`, config lives at
`/etc/claude-usage-widget/config.yaml`, provider credential copies are owned by
the dedicated `usagewidget` user, and secrets are in
`/etc/claude-usage-widget/usage-server.env`.

`/etc/claude-usage-widget/config.yaml`:

```yaml
listen_addr: 0.0.0.0:7823
poll_interval: 60s
providers:
  claude:
    enabled: true
    credentials_path: /var/lib/claude-usage-widget/.claude/.credentials.json
  codex:
    enabled: true
    credentials_path: /var/lib/claude-usage-widget/.codex/auth.json
  cursor:
    enabled: false
  grok:
    enabled: true
    credentials_path: /var/lib/claude-usage-widget/.grok/auth.json
  opencodego:
    enabled: true
    credentials_path: /var/lib/claude-usage-widget/opencode-go.json
```

`/etc/claude-usage-widget/usage-server.env`:

```text
USAGE_AUTH_TOKEN=replace-with-a-long-random-token
```

`/etc/systemd/system/claude-usage-widget-server.service`:

```ini
[Unit]
Description=Headroom usage API server
After=network-online.target
Wants=network-online.target

[Service]
Type=simple
User=usagewidget
Group=usagewidget
EnvironmentFile=/etc/claude-usage-widget/usage-server.env
ExecStart=/opt/claude-usage-widget/usage-server --config /etc/claude-usage-widget/config.yaml
Restart=on-failure
RestartSec=5s
NoNewPrivileges=true
PrivateTmp=true
ProtectSystem=strict
ProtectHome=true
ReadWritePaths=/var/lib/claude-usage-widget

[Install]
WantedBy=multi-user.target
```

This service keeps its config in `/etc` and permits writes only under
`/var/lib/claude-usage-widget`. The provider API therefore cannot save
on/off edits with this sample as written. Edit the config as an administrator
and restart the service, or use a config directory writable by the service.

Setup sketch:

```bash
sudo useradd --system --home /var/lib/claude-usage-widget --create-home --shell /usr/sbin/nologin usagewidget
sudo install -d -o usagewidget -g usagewidget -m 700 /var/lib/claude-usage-widget
sudo install -d -o root -g root -m 755 /opt/claude-usage-widget /etc/claude-usage-widget
sudo install -o root -g root -m 755 usage-server /opt/claude-usage-widget/usage-server
sudo chmod 600 /etc/claude-usage-widget/usage-server.env
sudo systemctl daemon-reload
sudo systemctl enable --now claude-usage-widget-server
```

Sign each provider in as `usagewidget` rather than copying your own credential
files. A copied sign-in shares its refresh token with the original, so whichever
copy refreshes first signs the other out. With each CLI installed where that user
can run it:

```bash
sudo -u usagewidget env CLAUDE_CONFIG_DIR=/var/lib/claude-usage-widget/.claude claude auth login
sudo -u usagewidget env CODEX_HOME=/var/lib/claude-usage-widget/.codex codex login
sudo -u usagewidget -H grok login
```

If you copy a file anyway, stop using the original sign-in. For
OpenCode Go, don't copy the OpenCode database: it holds every session the CLI
has recorded and can grow to many gigabytes, and copying a live database file by
file can produce an inconsistent copy. Instead, create
`/var/lib/claude-usage-widget/opencode-go.json` containing only your OpenCode Go
API key:

```json
{"opencode-go": {"type": "api", "key": "replace-with-your-opencode-go-key"}}
```

## Docker

The image default still binds to loopback inside the container, which is not useful for published ports. Override the bind and provide auth:

```bash
docker build -t headroom-usage-server ./server
docker run --rm -p 7823:7823 \
  -e USAGE_AUTH_TOKEN='replace-with-a-long-random-token' \
  -v "$HOME/.claude:/home/nonroot/.claude:ro" \
  headroom-usage-server --listen-addr 0.0.0.0:7823
```

Mount the Claude directory rather than the file: a single-file bind mount
can't be replaced and keeps showing the old file after the host's Claude Code
replaces it. With `:ro`, Headroom never refreshes; it uses the host's sign-in
until it expires, and the host's Claude Code refreshes it when it runs. The
mount exposes everything else in `~/.claude` to the container, read-only.

On a Linux host you can give the container its own sign-in instead, which
Headroom refreshes without touching yours:

```bash
mkdir -p ~/.config/headroom-docker/claude
CLAUDE_CONFIG_DIR=~/.config/headroom-docker/claude claude auth login
docker run --rm -p 7823:7823 --user "$(id -u):$(id -g)" \
  -e USAGE_AUTH_TOKEN='replace-with-a-long-random-token' \
  -e USAGE_PROVIDER_CLAUDE_CREDENTIALS_PATH=/claude/.credentials.json \
  -v ~/.config/headroom-docker/claude:/claude \
  headroom-usage-server --listen-addr 0.0.0.0:7823
```

On macOS, `claude auth login` keeps that sign-in in the Keychain instead of a
file, so use the read-only mount.

Provider API edits inside a container are lost when the container is removed.
To keep them, mount a writable config directory and pass the file inside it
with `--config`. Mount the directory, not just the file: config edits replace
the file atomically.

Add read-only credential mounts as needed. Every provider except Antigravity and Muse is enabled by default, so Grok and OpenCode Go only need their credential files made available—for example, mount the `~/.grok` directory, for the same reason as `~/.claude`, so `auth.json` lands at the path configured for the container user (override it with `-e USAGE_PROVIDER_GROK_CREDENTIALS_PATH=...` when the mount path differs). For OpenCode Go, mount a file containing only its key, in the format shown in the systemd sample, rather than the OpenCode database, and set `-e USAGE_PROVIDER_OPENCODEGO_CREDENTIALS_PATH=...` to the mount path. Muse Code and Antigravity run a CLI on the server's computer, and the image contains neither `muse` nor `agy`, so they report no usage there. The image holds only the `usage-server` binary: it has no `headroom` CLI, so Headroom's copy of `agy` can't be installed in it either.
