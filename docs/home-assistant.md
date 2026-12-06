# Home Assistant REST Sensor

Use Home Assistant's REST sensor to read the Headroom usage-server API. This is
a plain `configuration.yaml` example. This repository does not contain a Home
Assistant add-on.

The server default `127.0.0.1:7823` only works when Home Assistant runs on the same host namespace as the server. For a Raspberry Pi, NAS, or Docker host, run `usage-server` with a non-loopback bind and a bearer token:

```bash
USAGE_AUTH_TOKEN='replace-with-a-long-random-token' \
  ./usage-server --listen-addr 0.0.0.0:7823
```

Store the Home Assistant header value in `secrets.yaml`, including the `Bearer ` prefix:

```yaml
claude_usage_widget_auth: Bearer replace-with-a-long-random-token
```

## REST Sensors

The server endpoint is `GET /api/v1/usage`. It returns one array entry per
enabled provider, in a fixed order. With the default providers enabled, the
order is `Claude`, `Codex`, `Cursor`, `Grok`, `OpenCodeGo`, then `MuseCode`.
Antigravity and Muse (muse.ai) are off by default, and a disabled provider has
no entry. When enabled, `Antigravity` is index 6. `Muse` always follows it:
index 7 with Antigravity enabled, index 6 without it. Extra
Claude account rows such as `Claude (Work)` are appended after these, so adding
an account does not shift existing indexes. `Codex` is the compatible API name
for the provider Headroom displays as ChatGPT, `OpenCodeGo` is the API name for
OpenCode Go, and `MuseCode` is the API name for Muse Code. Indexes 0 through 4
are unchanged.

Upgrading from a server without Muse Code moves every extra Claude account row
down one place, or two with Antigravity enabled. Enabling Muse moves them down
one more, and enabling or disabling Antigravity afterwards moves `Muse` between
index 6 and index 7. Turning any provider on or off on a running server can
shift subsequent indexes without a restart. Prefer the per-provider endpoint
described below, which never depends on position.
Rows still exist for every enabled provider, so indexes stay unchanged even
when a provider is not signed in. The additive `account_presence` field is
`present` when Headroom found an account for that row and `absent` when it did
not.

The additive `auth` object describes sign-in state, source, and recovery hints;
existing sensor fields and plain HTTP keep working. Current servers can also
serve HTTPS on the same port. A self-signed HTTPS certificate requires
`verify_ssl: false` in a Home Assistant REST sensor (which disables certificate
verification), or a client/proxy implementing Headroom's token-based proof and
certificate pinning. Prefer a system-trusted certificate for direct Home
Assistant HTTPS connections.

The `current` and `weekly` sensors below are unchanged and remain valid: keep any existing configuration exactly as it is. `buckets` is a new, additive array field added alongside them, described in [Returned Fields](#returned-fields).

Copy this into `configuration.yaml` and replace `http://usage-server.local:7823` with your server URL:

```yaml
sensor:
  - platform: rest
    name: "Claude Usage Current"
    unique_id: claude_usage_widget_claude_current
    resource: "http://usage-server.local:7823/api/v1/usage"
    scan_interval: 60
    headers:
      Authorization: !secret claude_usage_widget_auth
    value_template: "{{ value_json[0].current.utilization | round(1) }}"
    unit_of_measurement: "%"
    json_attributes_path: "$[0]"
    json_attributes:
      - provider_name
      - primary_label
      - secondary_label
      - show_secondary
      - subtitle
      - primary_status_text
      - secondary_status_text
      - reauth_command
      - current
      - weekly
      - buckets
      - error
      - needs_reauth
      - is_success

  - platform: rest
    name: "Codex Usage Current"
    unique_id: claude_usage_widget_codex_current
    resource: "http://usage-server.local:7823/api/v1/usage"
    scan_interval: 60
    headers:
      Authorization: !secret claude_usage_widget_auth
    value_template: "{{ value_json[1].current.utilization | round(1) }}"
    unit_of_measurement: "%"
    json_attributes_path: "$[1]"
    json_attributes:
      - provider_name
      - primary_label
      - secondary_label
      - show_secondary
      - subtitle
      - primary_status_text
      - secondary_status_text
      - reauth_command
      - current
      - weekly
      - buckets
      - error
      - needs_reauth
      - is_success

  - platform: rest
    name: "Cursor Usage Current"
    unique_id: claude_usage_widget_cursor_current
    resource: "http://usage-server.local:7823/api/v1/usage"
    scan_interval: 60
    headers:
      Authorization: !secret claude_usage_widget_auth
    value_template: "{{ value_json[2].current.utilization | round(1) }}"
    unit_of_measurement: "%"
    json_attributes_path: "$[2]"
    json_attributes:
      - provider_name
      - primary_label
      - secondary_label
      - show_secondary
      - subtitle
      - primary_status_text
      - secondary_status_text
      - reauth_command
      - current
      - weekly
      - buckets
      - error
      - needs_reauth
      - is_success

  - platform: rest
    name: "Grok Usage Current"
    unique_id: claude_usage_widget_grok_current
    resource: "http://usage-server.local:7823/api/v1/usage"
    scan_interval: 60
    headers:
      Authorization: !secret claude_usage_widget_auth
    value_template: "{{ value_json[3].current.utilization | round(1) }}"
    unit_of_measurement: "%"
    json_attributes_path: "$[3]"
    json_attributes:
      - provider_name
      - primary_label
      - secondary_label
      - show_secondary
      - subtitle
      - primary_status_text
      - secondary_status_text
      - reauth_command
      - current
      - weekly
      - buckets
      - error
      - needs_reauth
      - is_success

  - platform: rest
    name: "OpenCode Go Usage Current"
    unique_id: claude_usage_widget_opencodego_current
    resource: "http://usage-server.local:7823/api/v1/usage"
    scan_interval: 60
    headers:
      Authorization: !secret claude_usage_widget_auth
    value_template: "{{ value_json[4].current.utilization | round(1) }}"
    unit_of_measurement: "%"
    json_attributes_path: "$[4]"
    json_attributes:
      - provider_name
      - primary_label
      - secondary_label
      - show_secondary
      - subtitle
      - primary_status_text
      - secondary_status_text
      - reauth_command
      - current
      - weekly
      - buckets
      - error
      - needs_reauth
      - is_success

  - platform: rest
    name: "Muse Code Usage Current"
    unique_id: claude_usage_widget_musecode_current
    resource: "http://usage-server.local:7823/api/v1/usage"
    scan_interval: 60
    headers:
      Authorization: !secret claude_usage_widget_auth
    value_template: "{{ value_json[5].current.utilization | round(1) }}"
    unit_of_measurement: "%"
    json_attributes_path: "$[5]"
    json_attributes:
      - provider_name
      - primary_label
      - secondary_label
      - show_secondary
      - subtitle
      - primary_status_text
      - secondary_status_text
      - reauth_command
      - current
      - weekly
      - buckets
      - error
      - needs_reauth
      - is_success
```

If you use array indexes, adjust them whenever enabled providers change. To
avoid index dependence, create one REST sensor per provider endpoint,
`/api/v1/usage/<name>`, such as `/api/v1/usage/Claude`, `/api/v1/usage/MuseCode`,
`/api/v1/usage/Muse`, or `/api/v1/usage/Claude%20(Work)`. The JSON paths then start
at `value_json.current.utilization` instead of `value_json[0].current.utilization`.
The named endpoint returns `404` while its provider is off or before its first
reading.

Muse is [opt-in on the server](../server/README.md#muse); read its terms note
before enabling it. Once enabled, read it by name so its position never matters.
Its only percentage meter is `weekly`:

```yaml
sensor:
  - platform: rest
    name: "Muse Usage Weekly"
    unique_id: claude_usage_widget_muse_weekly
    resource: "http://usage-server.local:7823/api/v1/usage/Muse"
    scan_interval: 60
    headers:
      Authorization: !secret claude_usage_widget_auth
    value_template: "{{ value_json.weekly.utilization | round(1) }}"
    unit_of_measurement: "%"
    json_attributes:
      - provider_name
      - subtitle
      - weekly
      - buckets
      - error
      - needs_reauth
      - is_success
```

## Returned Fields

Each provider entry has this shape:

```json
{
  "provider_name": "Claude",
  "provider_type": "Claude",
  "account": null,
  "primary_label": "Current Session",
  "secondary_label": "Weekly",
  "show_secondary": true,
  "subtitle": null,
  "primary_status_text": null,
  "secondary_status_text": null,
  "reauth_command": null,
  "current": { "utilization": 42.5, "resets_at": "2026-07-12T18:00:00Z" },
  "weekly": { "utilization": 17.0, "resets_at": null },
  "buckets": [
    { "id": "session", "label": "Current Session", "utilization": 42.5, "resets_at": "2026-07-12T18:00:00Z", "status_text": null },
    { "id": "weekly", "label": "Weekly", "utilization": 17.0, "resets_at": null, "status_text": null },
    { "id": "weekly_fable", "label": "Fable", "utilization": 5.0, "resets_at": null, "status_text": null },
    { "id": "extra", "label": "Extra usage", "utilization": 12.0, "resets_at": null, "status_text": "120 / 1000 credits" }
  ],
  "error": null,
  "needs_reauth": false,
  "is_success": true,
  "rate_limit_reset_credits": null
}
```

Optional strings and reset timestamps are explicit `null`. `is_success` is true only when `error` is `null`.

ChatGPT (`Codex`) and Claude responses may also include
`"rate_limit_reset_credits": {"available_count": 3, "account_fingerprint":
"<64 lowercase hex characters>", "usable_now": null, "kinds": null}`. For Claude,
`usable_now` is a boolean indicating whether an eligible next grant is usable
without an active cooldown, and `kinds` lists the reset kinds that currently have
resets available (an empty array when none). Each kind is `{"id", "label",
"available_count", "usable_now", "refills", "gives_back_weekly",
"expires_at", "next"}` in the fixed order `session`, `weekly`, `fable`, `full`;
`refills` lists the usage windows a grant clears (`session`, `weekly`,
`weekly_opus`, `weekly_sonnet`, `weekly_fable`), and `expires_at` is RFC 3339 UTC
or `null`. `next` is `null` when that kind would refuse, otherwise the upstream
grant whose `label` and RFC 3339 UTC `expires_at` Headroom would spend for that
kind right now; the label is trimmed, strips control characters, and is at most
160 characters. For Codex, `usable_now` and `kinds` remain `null`. This metadata
reports how many usage resets are currently banked and, when available, an
account fingerprint used to keep a manual action bound to the account whose
usage was checked. The fingerprint is otherwise `null`. The complete metadata
object is `null` when the count is unknown or the provider returned an error;
zero is a known count. The GET usage endpoints and Home Assistant sensors only
read this metadata and never redeem a reset. Headroom's desktop has a separate,
explicitly confirmed reset action.

The default Claude and ChatGPT (`Codex`) rows may also carry additive
`reset_automation`: `null`, or an object with `armed`, `armed_at`,
`window_ends_at`, `kinds`, `account_fingerprint`, and `last_event`. It reports a
server-owned automatic reset that was explicitly armed in the desktop. Sensors
can read it; the API never arms or redeems it from a sensor request, other
provider rows and extra Claude accounts report `null`, and an ended window is
never reported as armed.

`buckets` is always present, is `[]` on error, and lists every usage window a provider reports (typically `session` and `weekly`; model-scoped rows like `weekly_fable`; Cursor `auto` / `api`; OpenCode Go `monthly`; Antigravity's per-model-group `session_<slug>` / `weekly_<slug>`, such as `session_claude_gpt`; credit meters like `extra` / `on_demand` when the account has them enabled or has non-zero spend; and Muse's `weekly` plus a status-only `extra` when the account has a top-up balance). Optional `status_text` overrides the reset line (e.g. credit totals). `current` and `weekly` remain frozen compatibility fields so existing sensors keep working unchanged; Cursor preserves its legacy aggregate values there while exposing separate `auto` and `api` entries in `buckets`.


Usage buckets also expose optional `starts_at` and `detail_text` fields (explicit
`null` when unavailable). `starts_at` is the provider-reported UTC start of the
window ending at `resets_at`; Headroom uses valid starts for pacing and retains
its existing estimates for older responses. `detail_text` contains plain-text
billing context for hover details, without replacing `status_text` or changing
reported utilization. Cursor amounts are identified as plan-wide; Grok prepaid
balances are USD, and per-product percentages remain reported details rather
than independent allowance meters. No additional provider requests are needed.

Grok prepaid units and empty-object zero handling follow the
[official Grok Build billing client](https://github.com/xai-org/grok-build/blob/main/crates/codegen/xai-grok-shell/src/extensions/billing.rs).
