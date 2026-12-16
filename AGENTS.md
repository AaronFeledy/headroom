# Headroom agent guidelines

## Project overview

Headroom is a shared Qt Quick tray app for Windows, macOS, and Linux plus a Go usage API
server. It monitors Claude, ChatGPT, Cursor, Grok, OpenCode Go, Muse Code, and
(opt-in) Antigravity and Muse usage. The compatible API and configuration name
for ChatGPT remains `Codex`; OpenCode Go is `OpenCodeGo` in the API and
`opencodego` in configuration, Muse Code is `MuseCode` and `musecode`,
Antigravity is `Antigravity` and `antigravity`, and Muse (muse.ai, a different
product from Muse Code) is `Muse` and `muse`.

The canonical repository is `https://github.com/AaronFeledy/headroom`, with the
default checkout name `headroom`. The former repository URL redirects there.
For Go compatibility, module declarations and imports intentionally remain under
`github.com/AaronFeledy/claude-usage-widget`; do not rename them as incidental
branding cleanup.

## Layout

- `clients/desktop/` — primary Qt 6.12+ Windows/macOS/Linux UI, local-server manager,
  Windows credential-helper client, startup, diagnostics, and package updater.
- `packaging/headroom-manager/` — Go archive validator, stable launcher,
  installer, unified CLI, terminal dashboard, native Windows/WSL pairing,
  staged acquisition, transactional apply, rollback, and recovery.
  `internal/providertool` installs and removes Headroom's private copy of a
  provider's CLI (only Antigravity's `agy`).
- `packaging/` — per-platform assembly, public installers, pinned attribution
  sources, package contract, and fixtures.
- `clients/windows/` — retained .NET 8 WinForms reference/rollback client and the
  Windows credential-helper sources used by Headroom packages.
- `server/` — Go usage API, provider integrations, configuration, and
  Dockerfile. `server/app` is the shared runtime used by `headroom serve` and
  the retained `usage-server` shim. `server/providercli` is the public,
  read-only package that finds a provider's CLI; the manager imports it too.
- `tests/windows/` — Linux-runnable C# lifecycle and browser fixtures.
- `.github/workflows/headroom-packages.yml` — reusable five-desktop/six-CLI package and
  release gate used by PR and release entry workflows.
- `docs/` — migration plan, desktop parity audit, and Home Assistant REST sensor
  guidance.

## Architecture and compatibility

All desktop platforms default to Local mode. Headroom probes `127.0.0.1:7823`, attaches
to a compatible server, or starts the adjacent `usage-server` executable. A saved
remote address overrides this default. Local discovery and attached HTTP requests
never send saved bearer tokens or browser credentials. The bundled child uses
`--desktop-session`: a private stdin session token and stdout certificate identity
establish per-launch TLS trust for health, usage, version, and credential requests.
Do not replace certificate verification with PID checks or ignored TLS errors.
Headroom owns, stops, or hands off only a server process it started. Remote mode
accepts a normalized HTTP(S) base URL; nonempty bearer tokens are sent as
`Authorization: Bearer <token>`. Off-loopback servers also answer TLS on the same
port (`tls: auto`) with a generated identity under `<config base>/headroom/tls`.
A desktop or CLI with a token verifies that certificate through the
unauthenticated `GET /api/v1/tls/proof` HMAC challenge, pins it, upgrades a saved
`http://` URL to `https://`, and never downgrades. Over HTTPS, never send the
bearer token before the peer is system-trusted or pinned, and never replace a
pin without a new proof. If the upgrade fails, the CLI and desktop block authenticated HTTP, including
usage, refresh, and version checks. Tokenless HTTP is unchanged.

The public `headroom` command displays usage, `headroom serve` runs the server,
`headroom update` updates the managed installation, `headroom providers`
lists and turns built-in providers on or off and installs, removes, and signs in
Headroom's private copy of Antigravity's `agy`, and `headroom accounts`
lists, adds, signs in, changes, and removes extra Claude accounts in the server
config (`list --json` is a stable machine format).
`headroom serve --check-config` validates the configuration and exits without listening. Bare
CLI output refreshes in a terminal and prints once when piped; it does not start
a server or invent data. The live terminal dashboard can send one look at startup;
piped, `TERM=dumb`, `--once`, `--plain`, and JSON output never do.
With no explicit transport it can read the active
desktop's private snapshot, then fall back to localhost only when no desktop is
running. Desktop and CLI native updates share the same transaction manager.
Explicit Windows/WSL pairing stages both targets before either applies; never
infer it from hostnames, URLs, or a server's claim to be local. Cross-kernel
partial completion must remain visible and recoverable, never reported as
atomic. Managed `serve` receipts bind the executable, kernel process identity,
owner, arguments, and approved server environment. Shipped updaters read
`runtime/managed-serve.json` with unknown fields rejected while they wait for a
new server, so it keeps the 3.5.0 field set and newer readers ignore unknown
fields. The resolved config path recorded at readiness lives in
`runtime/managed-serve-config.json`, bound to the receipt's process identity and
removed with it; a 3.6.0 receipt's inline `config_path` is used only without a
matching sidecar. Readiness is acknowledged only after server
configuration and listener binding succeed. Linux/WSL supervision supports only
the current user's `headroom.service`; never infer an arbitrary unit name,
control system-wide units, or invoke sudo during an update.

Local remains the fresh-install default; SSH is the recommended remote option
in the UI, with direct HTTP(S) available separately. Preserve saved choices and
never fall back from SSH to HTTP. SSH mode uses system OpenSSH and a separate
saved SSH address. It requires
trusted host keys and key/agent authentication; never weaken host-key checking
or expose cookies in arguments. Linux/WSL standalone servers opt in with
`--ssh-access`, `ssh_access`, or `USAGE_SSH_ACCESS`. The fixed
`usage-server --ssh-stdio` receiver connects to the existing server through an
owner-only per-account Unix socket and validates the peer UID. It never creates
another provider poller or falls back to TCP. Native Windows receivers are not
supported; Windows, macOS, and Linux desktop clients can use Linux/WSL receivers.
The receiver allows the empty-body `POST /api/v1/usage/look` request alongside
usage reads and refresh.
The fixed receiver list includes the provider directory and literal on/off paths
for all eight built-ins; existing restricted keys gain these requests on upgrade.
The desktop's SSH allowlist (`SshTransport::allowsRequest`) mirrors that list
with the same literal paths, one per ID and never a wildcard; change both
together.
Keep usage, version, credential, and provider settings requests on the same
selected transport.

An explicit desktop **Update server** action uses the selected SSH connection
to run only `headroom update --this-install-only`. The remote managed CLI owns
validation, apply, service restart, and rollback; a successful command exit is
followed by SSH health checks for the exact target version. Never retry the update
command automatically, pass arbitrary commands/paths from the UI, weaken a
usage-only forced key, or expose this action over HTTP. Source, capture,
explicit-config, and system-managed desktop sessions cannot invoke it.

`headroom accounts` validates through the server's own config rules (the public
`server/accountconfig` facade, never copied rules) with the managed server's
recorded arguments, approved environment, and working directory. It checks the
requested account before running `claude auth login`, skips the login when the
directory already has a readable sign-in, writes `config_dir` with exactly the
string it passed as `CLAUDE_CONFIG_DIR`, and edits the config under a file lock
from its current contents. Without `--config` it edits the file a ready managed
`headroom serve` reports, and refuses to guess when a receipt exists but cannot
be verified. It restarts only a server Headroom started for the edited file:
a managed `headroom serve` supervised by the current user's `headroom.service`
(holding the install lock through readiness of a replacement that reports the
same file), or, with no managed receipt, the desktop's own Local-mode child via
the private async `restart-server` IPC request. The desktop answers `busy`,
`not_owner`, `other_config`, or `restarted` (60-second bound), never restarts an
attached or remote server, and capture and isolated sessions do not register
the request. If a restarted server fails, the command restores the previous
bytes only when the file still holds the edit and restarts once more; if the
restart cannot begin, the edit stays saved and is reported. Otherwise it prints
the restart step. Error output never echoes config contents. It never edits
Claude Code credentials or the Keychain, and tests never run a real `claude`
login, Keychain, or systemctl. In a managed installation (nonempty
`HEADROOM_INSTALL_ROOT` in the server's environment), extra accounts report
`headroom accounts login claude <id>` as their sign-in command; elsewhere the
`CLAUDE_CONFIG_DIR=... claude auth login` form remains. The desktop-session
identity includes the child's `config_path`.

`headroom providers` uses the same target selection and restart policy as
`headroom accounts`. Only `server/accountconfig` edits
`providers.<id>.enabled`: it keeps existing YAML nodes and comments, adds the
key only when changing a default, and refuses ambiguous layouts. Muse requires
the current notice ID when enabling would change the file or runtime; the
acknowledgement is not persisted. Antigravity has no notice and
`headroom providers enable antigravity` does not require `--accept-terms`.
Hand edits and environment overrides still apply at startup. A true no-op
doesn't lock or replace the file. A visible write with unconfirmed durability
still takes effect; `credstore.UpdateFileOutcome` reports this independently
of credential refresh, whose replacement results and retries remain unchanged. Before
disabling Claude or ChatGPT, the CLI makes one best-effort, read-only check
of its own environment's automatic-reset store. It never arms, cancels, or
redeems, and always warns after a permitted disable.

`headroom providers install <id> [--yes]`, `uninstall <id>`, and `login <id>` act
on this computer's private copy of a provider's CLI (only Antigravity's `agy`),
never on a server config or target. `install` also updates. It prints the
consent sentence with the real folder and downloads only after `--yes` or a yes
on a terminal; without either it fails. `enable <id>` offers the install only
when `agy` is missing and the platform is installable, once the enable is known
to be allowed and before it is written: `--install-cli` consents,
`--no-install-cli` declines, and without a terminal nothing installs without
`--install-cli`. A declined or failed install never stops the enable.
`--progress-json` and `--expect-dir` on `install` are the desktop's private
protocol and stay out of the usage text; `--expect-dir` is only compared with
the CLI's own folder. `uninstall` takes the installer's lock without waiting,
deletes `active.json` first, and leaves the folders and `install.lock`. `login`
is the one place Headroom starts `agy` interactively: the `agy` the server would
use, once, with no arguments, on the caller's terminal, at the user's request,
and never `usage`. Its environment drops `USAGE_AUTH_TOKEN`,
`HEADROOM_AUTH_TOKEN`, and `HEADROOM_AUTH_TOKEN_FILE`, and sets
`AGY_CLI_DISABLE_AUTO_UPDATE=true` only for Headroom's copy; a nonzero exit is
not an error.

Only `internal/providertool` downloads, and only on those explicit actions:
never add a background or scheduled manifest request. It makes one `GET` of the
fixed manifest URL (10 seconds, 16 KiB), then one of the release URL, which must
equal the exact string built from the manifest's version and this platform
(512 MiB, 45 minutes, sha512 computed while streaming). Neither request follows
a redirect or sends a credential or cookie, and error text never includes a
response body, header, or proxy URL. Its extractor accepts exactly one regular
file named `antigravity`, 1 byte to 512 MiB; Windows artifacts are the bare
executable. The order is fixed: a preflight that only reads
(`contract.ValidateInstallRoot`, `providercli.CheckAncestors`, and the manager's
private-storage rule on every existing folder from `tools` down and on
`install.lock`), create what is missing, take `install.lock` without waiting,
then sync the new slot and `versions/` before `active.json` is replaced
atomically, sync the platform folder, and prune the other slots. Never create,
chmod, re-ACL, or request anything before the whole preflight passes, and apply
private protection only to a folder this process just created. Never unlink
`install.lock`, never move or rewrite the slot `active.json` names, and never
prune after a pointer whose folder sync failed: that result is a success
reported as not durable. A failure or cancellation before the switch removes
the new slot and leaves the previous copy exactly as it was. The installer never
executes the download or starts any process (no shell, `tar`, `xattr`,
PowerShell, package manager, or `agy install`), clears the macOS quarantine
attribute and Windows zone mark in process, writes nothing outside
`<root>/tools`, edits no `PATH` or profile, and never uses a path from a flag or
a server as a write target. It uses the `contract` seams in `guard.go` and keeps
no copy of the manager's link, lock, owner, or DACL code. Tests inject the
transport and the login runner; they never download or run a real `agy`.

The server changes provider settings only through `server/accountconfig`. Its
`GET /api/v1/providers` reports all built-ins; `PUT /api/v1/providers/<id>/enabled`
changes a built-in, never an extra Claude account. Both reject `Origin` or
`Sec-Fetch-Site` and, after bearer authentication, answer `403 tls_required`
over plain TCP when a token is configured. HTTPS and the trusted SSH Unix socket
are allowed; only the socket handler sets the private context marker, never a
request header. PUT accepts strict JSON up to 1 KiB and uses one five-second
context created before the provider mutex. Lock order is provider mutex,
shared/exclusive arm admission, automatic-reset store lock, config file lock,
then poller lock. The disable guard for default Claude and ChatGPT reads pending
authorization with the store lock held; armed, in-progress, or unverifiable
state refuses the change. The arm handler shares admission; the disable owns it
exclusively. The server applies the runtime change inside the config file lock
after validation and any visible replacement. Each directory entry, and the
PUT reply's `provider`, carries an additive `cli` object for the server's own
platform and environment: `command`, `state` (`missing`, `present`, or
`managed`), `version`, `installable`, `platform`, `install_dir`, and
`install_command`. It is `null` for a provider with no CLI descriptor (every one
but Antigravity). `install_command` is `headroom providers install <id>` only
when `installable` and the server's environment has a nonempty
`HEADROOM_INSTALL_ROOT`. The lookup only reads, never runs under the provider
mutex or the config lock, runs at most once per provider at a time, and is
bounded by the request's deadline (five seconds for the GET, what is left of the
PUT's context): on timeout the entry carries `"cli": null`, and a committed
toggle is still reported as committed.

Constructors for built-ins registered while off do no I/O; Claude resolves the
system Keychain account on its first read. Grok is constructed only when enabled,
at startup or on its first toggle, and the toggle bounds Windows WSL discovery
and read-only construction probes with the PUT context. A stalled filesystem
syscall may finish independently. Runtime edits use the startup-resolved config
path and never invoke migration. Enabling checks the built client's effective
config fingerprint under the file lock; a mismatch requires a restart. The poller
captures and validates a generation at every reservation. A toggle never waits
for a fetch, clears credentials, discards spacing or presence, or announces a
completion from a superseded generation to the after-poll observer.

Claude credentials are discovered unless `providers.claude.credentials_path`
names a file (then only that file is read): Claude Code's macOS Keychain item
(macOS only), `~/.claude/.credentials.json`, the WSL home's file (native Windows
only), then OpenCode's `auth.json`. This mirrors Claude Code, which reads the
Keychain before its file. Extra accounts set `config_dir`, the `CLAUDE_CONFIG_DIR`
used at sign-in, and never fall back to other sources. The 3.5 spelling
`credentials_path: <dir>/.credentials.json` still loads as `config_dir: <dir>`
with one deprecation warning per account; any other file name or a relative path
is rejected, and `config_dir` wins when both are present. Their Keychain service is
`Claude Code-credentials-` plus the first 8 hex digits of SHA-256 over the NFC
form of `config_dir` exactly as written after `~` expansion. Only a missing item
permits a second lookup with trailing slashes removed or one slash added; no
other spelling is tried. Files and uniqueness use the cleaned path. Claude's
`auth.checked` lists only examined candidates through the selected one, including
failed discovery: `keychain` or `cli`, with `signed_in`, `signed_out`, `locked`,
`unreadable`, or selected `expired` status. Keychain access is read-only through
`/usr/bin/security find-generic-password`: never write, delete, unlock, or
change ACLs, and never refresh a Keychain token (Claude Code owns refresh and
its write lock). Every file refresh goes through `credstore.RefreshTokens`, the
one owner of the spent-pair rule: a file that no longer holds the spent access
and refresh tokens is adopted without an exchange, the exchange runs at most once,
and the result is saved only while the file still holds that pair (a successor
already on disk counts as saved; anything else is discarded). `credstore.Refresh`
writes through symlinks, refuses known unsaveable stores with a typed
`*NotWritableError` before any exchange, retries a failed commit up to four more
times on freshly read bytes, and finishes a commit even after the poll is
canceled; exchanges use detached bounded contexts. A refresh that still can't be
saved is lost and logged as such; never log tokens. Claude Code files take
`.oauth_refresh.lock` in the credentials file's own directory, then the legacy
`<resolved directory>.lock`, with five-second heartbeats and 60-second staleness,
and verify and renew them just before the POST. Headroom writes no
`.oauth_refresh.lock.owner` record, so only its heartbeat prevents stale
reclamation. Native Windows refuses to refresh files in WSL because 9P rejects
byte-range locks. Codex and Grok refresh only after expiry (Codex-file tokens
only on 401/403) because their CLIs share no lock with Headroom. Locked or unavailable Keychains
carry no sign-in command; expired Keychain sign-ins keep their command and explain
that Claude Code owns refresh. Tests use fake Keychains; the macOS-only native
fixture requires `HEADROOM_KEYCHAIN_FIXTURE=1`, uses only disposable synthetic
items, and restores the user search list and default keychain. `server/app` tests
disable the system adapter in `TestMain`.

The server defaults to `127.0.0.1:7823`. Off-loopback binds require `auth_token`,
`USAGE_AUTH_TOKEN`, or `--auth-token` before listen/provider construction.
Cursor credentials come, in order, from cursor-agent's auth file, the Cursor
app's `state.vscdb`, Firefox profiles on the server machine (Chromium profiles
are detected, never decrypted), then credentials pushed by a desktop or the API
(memory only). A native Windows server decrypts the app's `cursor-safe-storage:v1:`
sign-in (a `v10` AES-GCM blob) with the key in that Cursor root's `Local State`,
unprotected by the current user's DPAPI without UI. Other versions, failed
decryption, and every other platform, including WSL reading Windows profiles,
report the app as `encrypted`; discovery continues and the value never goes
upstream.
WSL servers also check the Windows side. Discovery does not depend on a loopback bind.
Cursor and Muse share the browser profile list and cookie reader in
`server/internal/browsercookie`; a change there must leave Cursor's candidate
names and order unchanged. Firefox stores cookie expiry in milliseconds from
schema 16 onward, and in seconds in older schemas.

OpenCode Go reads the OpenCode CLI's credential store read-only and rereads it
every poll without a cache; never write, refresh, or rotate it, including console
tokens. An API key (`auth.json`, or the V2 `credential` table) comes before a
console sign-in (the 1.x `account_state`/`account` rows, or a V2 row with
`metadata.orgID`). Migration `20260805200742_import_legacy_credentials` gates the
generations during discovery: the table counts only with it, `auth.json` only
without it or when written after it, and a 1.x console account only when
refreshed after it, so a V2 sign-out never revives anything; an explicit
database skips that check. When both stores hold a key the newer write wins
(ties to the table), and a winner that is invalid or expired is reported, never
replaced. Rows sort as the CLI sorts them (`opencode-go` before `opencode`, then
`active DESC, time_created DESC, id DESC`): never filter `active = 1`, refuse two
active rows for one integration, and treat OAuth `expires: 0` as no expiry. A
console credential is used only on the usage endpoint's own origin and sends
`x-opencode-org-id`. Each poll makes one
`GET https://opencode.ai/zen/go/v1/usage`; a console sign-in may add one cached
(5-minute) same-origin `GET /console/api/billing/status` for
`usage_details.finances`, whose failure never degrades usage or auth. The
bearer token never follows a redirect to another origin, and reported
percentages are already 0-100 and never scaled. The `session` (`5-Hour`),
`weekly`, and `monthly` meters carry no reported window start, so clients assume
five hours, seven days, and the calendar month ending at the reset. It has no
browser-credential push, credential route, SSH forward other than the shared
on/off route, other usage details, or resets; do not add them without an
explicit task.
Full rules, source names, sign-in guidance, and the upstream contract test are
in `server/internal/providers/opencodego/doc.go`.

Muse Code and Antigravity read usage only by running a CLI through
`server/internal/clirun`: fixed arguments, no terminal, capped output, no
`USAGE_AUTH_TOKEN`, `HEADROOM_AUTH_TOKEN`, or `HEADROOM_AUTH_TOKEN_FILE` in the
child's environment, and the process tree killed on timeout. The CLI is the
user's own or, for Antigravity when none is found, Headroom's private copy.
Acquiring that copy is a separate, credential-free download done only by the
manager, never by the server. Never open, decode,
refresh, or send either product's token, call their HTTP APIs, or log or return
CLI stderr. Both poll
five to thirty minutes apart and report every failure as `FailureOther`, so a
failed run is never retried within seconds; a failure after the process started
sets `FetchFailure.Responded`, so a manual refresh cannot start another run
inside the spacing. Neither has a browser-credential
push, credential route, SSH forward other than the shared on/off route, usage
details (except Antigravity's `credits`), or resets; do not add them without
an explicit task. Tests never execute a real `muse` or `agy`; they inject a
`clirun.Runner`. Full rules are in each package's `doc.go`.

Muse Code is enabled by default and runs `muse usage --json` (30-second bound)
because Meta's Model API Terms section 3.2 limit the subscription credential to
the coding harness. The auth file is `providers.musecode.credentials_path`,
`$MUSE_AUTH_PATH`, `$XDG_CONFIG_HOME/muse/auth.json`, then
`~/.config/muse/auth.json`, and only its schema version, mechanism, storage, and
email are decoded. The CLI runs only for an `oauth` sign-in; a missing file is
signed out and `api_key` is signed in with a no-allowance error, both without a
process. The child drops `META_API_KEY` and sets `MUSE_NO_AUTO_UPDATE=1`,
`MUSE_LOGIN=0`, `MUSE_LAUNCHER_INSTALL=0`, and `NO_COLOR=1`. Meters are `session`
(`5-Hour`) and `weekly`, never scaled, with the tier as subtitle; an idle
five-hour window is omitted, not zero.

Antigravity is disabled by default and stays opt-in
(`providers.antigravity.enabled`). Its notice was removed because section 6
of Google's Antigravity Terms permits running the unmodified CLI headlessly
and Headroom never reads Antigravity credentials. It stays opt-in because it
runs `agy usage --json` every five to thirty minutes, and on Windows a failed
sign-in can open a browser. Each poll uses the official quota subcommand
without starting a conversation (CLI 1.5.22 or newer required), with
`AGY_CLI_DISABLE_AUTO_UPDATE=true` (90-second bound), and ignores
`credentials_path`. After a successful usage run it may also run
`agy -p /credits --output-format json` the same way (20-second bound, cached 10
minutes fresh and 30 stale, skipped when the fetch budget can't cover it) for
`usage_details.credits`; its failure never degrades usage or auth. On Unix,
failing `open` and `xdg-open` shims lead `PATH` and `BROWSER` so a failed
sign-in cannot open a browser; Windows has none. Gemini maps to
`session`/`weekly`, `3p` to `session_claude_gpt`/`weekly_claude_gpt`, and other
groups to `session_<slug>`/`weekly_<slug>`; disabled buckets are omitted.
The same run applies to the user's own `agy` and to Headroom's copy. Headroom
does not redistribute `agy`: the user's computer downloads Google's unmodified
release from the manifest Google's own installer uses, checks Google's sha512,
and neither modifies nor runs it while installing. Never say Google endorses
this or call the manifest endpoint a documented API.

`server/providercli` resolves `agy` on every poll: the fixed locations
(`~/.local/bin/agy`, `/opt/homebrew/bin/agy`, `/usr/local/bin/agy`; on Windows
`%LOCALAPPDATA%\agy\bin\agy.exe`), then `PATH`, then Headroom's copy. A hit
that resolves inside Headroom's own folder is not the user's own, and the user's
own always wins. The copy lives in `<root>/tools/antigravity/<platform key>/`,
where `<root>` is an absolute `HEADROOM_INSTALL_ROOT`, else
`%LOCALAPPDATA%\Headroom` on Windows, `~/Library/Application Support/Headroom`
on macOS, and elsewhere an absolute `$XDG_DATA_HOME/headroom`, then
`~/.local/share/headroom`. Relative overrides are ignored so the server and the
CLI agree. `active.json` names a slot under `versions/` that holds the
executable and `.install-complete.json`. The copy is read, and written, only
where no other user could replace a path component.
`providercli.CheckAncestors`, called by the reader on every lookup and by the
installer first, requires each directory from the filesystem root down to
`<root>` to be a real directory, not a symlink, owned by root or the current
user, with no group or other write bit unless it is a root-owned sticky
directory. That is the rule `server/internal/sshaccess` applies to the SSH
socket's directories; Windows checks reparse points, owner, and DACL instead.
On macOS the rules read owner and mode bits only and do not examine extended
ACLs, as the manager's private-storage check also does not.
From `tools` down the reader requires real directories and regular files owned
by the current user with no group or other write bit (read bits are tolerated)
and the owner's execute bit on the executable. A copy that fails either rule is
invisible: never weaken them, for example for group-writable folders, and never
make the reader repair anything. A size that differs from the record keeps the
copy usable with its version unknown. Sign-in has four cases: no `agy` reports
`sign_in_command` null and `Antigravity CLI (agy) not found.`; the user's own
reports `agy`; Headroom's copy on a managed install (nonempty
`HEADROOM_INSTALL_ROOT` in the server's environment) reports
`headroom providers login antigravity`; Headroom's copy elsewhere reports
`providercli.SignInCommand`'s path form. The credential epoch is the binary path
for the user's own `agy` and the platform folder for the copy, so an update
keeps last-good meters and `resets_at`. The package creates, writes, locks,
downloads, and starts nothing, imports no `net/http`, and names no download host
or manifest URL. Keep every HTTP client, download, extraction, lock, and write
path for the copy out of the server module, and never add a route, SSH forward,
`SshTransport::allowsRequest` entry, IPC request, or `usage-server` mode that
lets a client start an install. `agy` is started in exactly two places: the
provider's `usage --json` and `-p /credits` runs through `clirun`, and
`headroom providers login`.

Muse is disabled by default and stays opt-in (`providers.muse.enabled`):
muse.ai's Terms (effective 2026-11-17) forbid reverse engineering and bulk
scraping, and its `robots.txt` prohibits automated collection without written
permission. Keep the terms note beside the enable instructions in
`server/README.md`. muse.ai has no usage API: discovery fetches `https://muse.ai/`
with the cookie, finds the `fetchSubscriptionAction` server-action ID in the
page's script chunks (fetched without any cookie; never use
`fetchSubscriptionPlansAction`), and each reading POSTs that action. Read and
send only the `hatch_sess` cookie for host `muse.ai` or `.muse.ai`, only to
muse.ai, and never follow a redirect; never log, return, or persist it. Sources
are, in order, Firefox profiles on the server machine, including Windows
profiles from WSL (only with `browser_credentials`, default true; Chromium
profiles are detected, never decrypted), then a value a desktop pushed through
`PUT /api/v1/providers/muse/credentials` (memory only, SSH-allowlisted, sent by
the Windows credential helper's `muse` request under the Cursor sharing rules).
For Muse, ignore partitioned and first-party-isolated Firefox cookies. A profile
with distinct unexpired `hatch_sess` values for path `/` after that filter is
`unreadable`: send neither and try the next source.
The action ID lives in memory only after a reply parses; a 400, 404, or 409
permits one rediscovery and one retry, then the reading reports that muse.ai
changed. After every attempt, answered or not, the next scheduled poll is a random
30 to 60 minutes away, or the configured poll interval when it exceeds 60 minutes.
Rate limits may move it later, never earlier. Inside a scheduled or look reading, a
request that gets no answer, a 408, or a 5xx is repeated once after about one
second (0.8 to 1.2), as the same request with the same sign-in and discovery
state; Go's HTTP transport may replay a request on a reused connection outside
that budget. No prompt retry applies to a valid `Retry-After`, a 429, a refused
sign-in, a certificate error, the muse.ai-changed path, or a manual or pushed
read. A manual refresh or a new shared sign-in may read sooner than the schedule, but never within
five minutes of the last reading that connected to muse.ai, answered or not.
`POST /api/v1/usage/look` reads only opted-in providers (currently Muse), at least
five minutes after the last attempt finished even if it never connected. It
skips a provider that is busy or still subject to spacing or cooldown. A look
reading replaces the next scheduled delay and does not start a refresh round.
The desktop may send it when the window or tray popup opens, or on a `usage` IPC
request with `"look":true`, only with a cached Muse row and at most once per five
minutes per connection. Capture never sends it. Never send a look's bearer
over plain HTTP, or start a cache read or credential recovery because of one.
Discovery is bounded
(4 MiB per page or chunk, 24 MiB total, 20 seconds per request), with a
90-second asynchronous fetch timeout. Meters are
`weekly` (percent, never scaled, with the account's own reset time) and a
status-only `extra` (`Additional tokens`) only for a positive top-up balance,
with the tier as subtitle. There is no sign-in command; `sign_in_url` is
`https://muse.ai`. Its only usage detail is `finances` with the top-up balance
as `prepaid_remaining_minor`, and it has no resets; do not add them without an
explicit task. Tests never contact muse.ai or read real browser profiles: they
inject a transport and use synthetic cookie databases in temp directories, and
never print cookie values. Full rules are in
`server/internal/providers/muse/doc.go`.

Provider rows keep the fixed order in the poller's `providerRank` (`Claude`,
`Codex`, `Cursor`, `Grok`, `OpenCodeGo`, `MuseCode`, `Antigravity`, `Muse`), then
extra Claude accounts, because Home Assistant sensors address rows by index. Append a
new provider; never sort it between existing ones. Runtime toggles add or remove
rows in that order and can shift indexes immediately.

Keep these compatibility contracts unless the task explicitly changes them: Go
modules/imports, `usage-server` binary, legacy service names/paths, API provider
key `Codex`, and snake_case API fields. Every spelling a released
`server/config.example.yaml` documented keeps loading: renaming or removing a key
needs a load-time migration in the same change, and the released examples in
`server/internal/config/testdata` must keep loading. A file that a newer version
writes and an older updater reads during update or rollback never gains a field
that older reader rejects. Default server config locations are
`${XDG_CONFIG_HOME:-$HOME/.config}/headroom/config.yaml` on Unix and
`%APPDATA%\Headroom\config.yaml` on Windows. Legacy `claude-usage-widget` /
`ClaudeUsageWidget` config locations migrate automatically and must stay readable:
Unix leaves a compatibility symlink; Windows keeps the legacy file. Use the
same folder for desktop `settings.json`, copying the previous
`Headroom/Headroom/settings.json` once and keeping it, while instance identity
stays on the previous path. Use the canonical Headroom repository URL for public
acquisition and user-facing links
while accepting the former repository's exact release URLs where updater
compatibility requires it.
Headroom displays `Codex` as ChatGPT, `OpenCodeGo` as OpenCode Go, and `MuseCode`
as Muse Code. On first
normal Windows launch it may import
`%APPDATA%\ClaudeUsageWidget\settings.json`; the retained WinForms project is not
the default packaged UI.

Desktop settings saves pass one named patch map to `Controller::saveSettings`
(`mode`, `url`, `token`, `interval`, `notifications`, `forgetToken`, `sshUrl`,
`shareBrowserSignIns`, `trayProvider`, `unusedReminders`, `showRemaining`): absent keys keep their
values, and unknown keys or wrong types are rejected. An absent or empty token
keeps the saved token only for the same address; never carry a token to another
server. The tray shows the first provider (`trayProvider: first`, the default)
or, with `constrained`, the provider whose most constrained fresh percent meter
has the highest shared warning tier, then percent used, and its ring shows that
meter. A challenger needs a higher tier or a five-point lead; failed, stale,
status-only, and expired-window readings never rank or hold the tray, and the
selection is kept during an outage. Desktop reminders fire once per boundary,
24 hours and 1 hour ahead, for banked reset expiry (Claude `kinds[].expires_at`
and currently valid Grok `reset_inventory` windows), unused weekly allowance
(`unusedReminders`, default off), and a session used up or available again.
Weekly and session reminders include Antigravity's per-group meters.
With a current server, `server/internal/activity` evaluates transitions after a
completed poll, alongside the independent automation observer. Only the local
server flag `--event-hook` can select a hook. Read-only usage replies carry
`warning_level`, window `history` and up to 24 `usage_events` per row. Pending
decisions use null. The desktop owns delivery and acknowledgement. Store
only hashed row and account keys, meter IDs, times, percentages, counts, and
transition state under the default config directory. Reading a snapshot must
never trigger a hook, a new poll, or a redemption.

For older servers without `usage_events`, desktop reminders run after the
banked-count observe and before early-reset detection, on
snapshots, credential recoveries, and the 30-second tick while Ready, and make no
requests. Disabled reminders and reminders for pinned hidden rows are recorded
silently so enabling reminders or showing a card never replays them. The
ledger `<settings basename>.reminders.json` beside `settings.json`
stores only a hashed scope (row key and account fingerprint), type, meter,
boundary, and phase bits; it matches boundaries within 60 seconds, keeps two
days and at most 512 records, is owner-only, replaces a corrupt file, leaves a
newer schema untouched in memory only, and retries a failed write on the next
evaluation. Reminders never consume resets or keep redemption handles.

Credit delta tracking in the desktop UI persists each provider row's last-viewed
balance in `<settings basename>.credits.json` beside `settings.json` (disabled
in capture mode), storing only a SHA-256 hash of the connection, row key, kind,
and unit alongside the numeric amount (owner-only, max 256 records, newer schema
left untouched read-only). Non-monetary credit balances (ChatGPT/Codex and
Antigravity) travel in additive `usage_details.credits` (omitted when absent),
while USD prepaid balances travel in `usage_details.finances[].prepaid_remaining_minor`
(Claude via `/api/oauth/usage` `spend.balance` or cached `/api/oauth/organizations/:orgUUID/prepaid/credits`,
Grok via `/v1/billing?format=credits`, Cursor via cached `GetUserPrepaidBilling`,
OpenCode Go console sign-ins via cached same-origin `/console/api/billing/status`,
and Muse via `topupBalance`). Failed, stale, or unknown readings never corrupt
saved credit baselines.

The API contract is frozen in `server/internal/usage`: optional strings and
reset timestamps are explicit `null`; `is_success` is derived from
`error == null`; `buckets` is always present and empty on error; `auth` is
always present with `state`, `source`, `sign_in_command`, `sign_in_url`,
`accepts_browser_credentials` (true only for Cursor and Muse), and `checked`, and
desktop sign-in copy is composed from it. Cursor keeps `needs_reauth` true while signed out or expired so older
desktops still forward browser sign-ins. Providers exit
through `usage.FromBuckets` / `WithBuckets`, which normalize order, remove
duplicates, and cap at 12. Shared IDs include `session`, `plan`, `auto`, `api`,
`credits`, `session_<slug>`, `weekly`, `weekly_<slug>`, `monthly`, `extra`, and
`on_demand`. Cursor Grok Bot
is `weekly_grok_bot`. Credit meters appear only when enabled or nonzero.
The poller keeps `resets_at` stable for a window. A successful reading whose
reset lands within a minute of the previous reading's for the same provider row,
non-null credential epoch, and meter keeps the previous time, so clients compare
it exactly and any change is a new window.

Every usage row carries `account_presence` (`present` or `absent`) so clients
show only providers the user has. A row is present when it is an extra Claude
account, when this server has seen it present before, or when its reading
proves a sign-in exists: state `signed_in` or `expired`, a selected source, or a
`checked` entry that is `signed_in`, `expired`, or `encrypted` (never `locked`,
`unreadable`, or `signed_out`). The rule lives in `server/internal/usage`, and
providers stay free of presence special cases. The add-only memory is
`provider-presence/seen.json` beside `reset-automation/`; it stores only row
keys and first-seen times, never blocks startup or a poll, and stays read-only
under a newer schema. Absent rows remain in the API: Home Assistant indexes and
the desktop's Cursor and Muse browser-sign-in pushes depend on them, and absent providers
never make `/api/v1/health` degraded. Clients treat a missing or unknown value as
present. The desktop and CLI text dashboard hide absent rows; the desktop also
excludes them from the tray, attention count, and filter. The desktop keeps
every row for IPC, credential sharing, and resets. Hiding a present row with
`signed_out` or `expired` auth adds its key to `hiddenProviders` until it signs
in; hiding any other present row adds its key to `pinnedHiddenProviders` until
explicitly shown. Settings lists saved hides with no directory entry or current
row in a separate section after the listed rows.
Show removes the key from both lists even without a row or connection.
Both lists are saved outside the `saveSettings` patch map with no schema
version change. Pinned hidden rows still advance their warning, early reset,
banked-count, and reminder baselines without posting those notices. Automatic
reset outcomes and app update notices are unchanged.

**Settings > Providers** is the desktop's provider manager. `providerStatus`
merges the server's directory (`GET /api/v1/providers`, the eight built-ins in
catalog order) with usage rows, followed by any reported row the directory
doesn't name and then extra Claude accounts. Status is the first match of `off`,
`waiting` (on, no row yet), `not_found` (`account_presence: absent`),
`needs_sign_in`, and `connected`; `hidden` is a separate flag. Without a
directory the list is the usage rows alone. `enabled` is always the server's
state: the checkbox shows the requested state only while its own PUT is in
flight, then returns to the server's. Extra accounts have no on/off. Sign-in
command, **Open** link, and where-to-sign-in lines come from
`Controller::loginCopy`, so a link appears only when signing in on this computer
helps. The row's note shows `error` (a refused change) and `toggle_note`
(`locked_by`, or a save the server couldn't confirm); `environment` disables the
checkbox, while `config_unwritable` and `config_busy` leave it enabled so the
next click retries. While the capability is `supported` the list says a change
applies right away, because the checkboxes don't wait for **Save & connect**.
Turning Muse on opens the server's notice inline as plain text and sends
`terms_accepted` only after the acknowledgement, which is asked for every time.
Antigravity has no notice, so its checkbox turns it on like any other
provider's. The acknowledgement is bound to the notice ID it was given to: a
notice replaced by a directory refresh or a `terms_required` reply shows the new
text and clears it, and the PUT carries the acknowledged ID, never a newer one.
Notice links are kept only when `https` with a host and no user info. In SSH and
HTTP(S) modes the list says changes apply to everyone using the server. A ready
dashboard with no card names the reason: every provider off, first reading
pending, no account found (at least one `not_found` row that isn't hidden,
listed with its command and **Open** link, or with the where-to-sign-in lines
only when it has neither), or every card hidden, each with an action that opens
Settings at Providers. With no rows at all, the dashboard shows "Checking your
providers" and no action while the capability is `unknown`; `unsupported`,
`insecure`, and `unavailable` keep the "No providers enabled" copy.

An enabled row whose directory `cli.state` is `missing` or `managed` offers
**Install agy…** or **Update** only when all of these hold: Local mode with an
owned or attached server, a verified provider transport,
`UpdateService::verifiedCliAvailable()` with no Headroom update busy, an
executable `headroom-cli` beside the application, a server `platform` on this
computer's operating system, `installable`, and a nonempty `install_dir`.
Opening the consent snapshots the entry's `state`, `platform`, `install_dir`,
and the connection generation; confirming repeats the whole test and starts
nothing when any of them changed. The desktop then runs only the adjacent
`headroom-cli providers install antigravity --yes --progress-json` with
`--expect-dir <install_dir>`. The helper compares that folder with its own and
refuses a difference; a directory value is never a write target. Its JSON-lines
protocol (schema 1, one final `done` or `failed` line, closing stdin cancels) is
private to the two: the desktop shows only text it authored and never shows or
logs helper stderr. A helper that ends without a valid final line is `unconfirmed`:
the row says the outcome is unknown, never that nothing changed. Every finished
install refetches the directory, and a completion from an older connection
generation is dismissed unseen. Every other case shows guidance only. **Copy**
is offered for an install command only when the `antigravity` entry's
`install_command` is byte-for-byte `headroom providers install antigravity`, and
the desktop shows and copies its own constant, never the server's bytes. SSH and
HTTP(S) modes therefore show where `agy` is missing, or that Headroom's copy is
in use on the server, with at most that command and never Install or Update. The
desktop never starts `agy`, has no remove or sign-in button, starts no helper in
capture mode, and makes no manifest request, including when Settings opens.
Quitting during an install closes the helper's stdin and waits up to 3 seconds.

The directory GET and the on/off PUT are sent only over a verified transport,
checked before a request is built: Ready on the current connection generation
after an accepted snapshot, no TLS proof in flight or upgrade due, and Local
(the bundled child's session, or an attached server with no bearer token), SSH,
remote `https`, or remote `http` with no saved token. Remote `http` with a saved token never
gets them: the capability is `insecure`, as it is for a `403 tls_required`
reply. They use their own reply slot, are dropped on a changed generation,
never change the connection status,
and are never sent in capture mode or while a reset request is busy. A directory
is wanted when the connection becomes Ready, when Settings opens (which also
clears earlier row errors), and after a toggle; a deferred one runs at the next
Ready. A successful toggle requests usage once. Version skew: `404`, `405`, or
the SSH receiver's code-less `400 invalid request` is `unsupported` (rows, Hide,
and Show only, with an "update the server" hint); for either request any other
`401`/`403`, other code-less SSH `400`, a redirect, or a failed peer check is
`unavailable`, and so is a directory GET that fails or can't be read. An
unreadable PUT reply not covered by those rules is that row's `error`,
followed by a directory refetch. An older desktop never calls these routes.

The Usage meters setting and the context menu on percentage meters share
`showRemaining`. It affects the display of the meters and tray only. Preserve
ordinary clicks and card dragging. The default displays usage consumed.

Additive `usage_details` and nullable bucket `measurement` are defined in
`server/internal/usage/details.go` and `types.go`. Preserve legacy fields, stable
IDs, `current`/`weekly`, and `detail_text` fallbacks. Missing/null measurement
keeps legacy heuristics; explicit `status` or an unrecognized value must suppress
percent bars/rings and pace despite numeric legacy `utilization`. Unknown detail
values/lists stay null, known-empty lists stay empty, and explicit zero stays
zero. Preserve `ok`/`stale`/`unknown`/`unsupported` and original `observed_at`.
Ordinary usage errors expose null details; optional enrichment failure must not
change auth. Keep enrichment bounded and caches credential/context-scoped.

Cursor's known weekly context requires authoritative current-period usage with
checked epoch-millisecond/RFC3339 source timestamps; never substitute a stale
monthly zero on failure. Preserve legacy monthly/request mappings for older
accounts and payloads. Grok weekly credits and its optional monetary ledger have
independent periods; never attribute historical spend to the active week.
Reported USD minor units are not provider credits. Restricted grants never join
prepaid balance; preserve individual expiry and unknown scope. Product-reported
percentages are breakdowns, not independent quotas or a sum. `shared_pool` is
only its row's explicit pool context: do not join Cursor Grok Bot to standalone
Grok from percentages, labels, or `isUnifiedBillingUser`. Absent proof, keep
scope unknown and allowances separate. Show only known, meaningful metadata;
do not add banking/billing mutations or change auth flows.

Grok `usage_details.reset_inventory` is strictly read-only count, validity, and
expiry metadata, never `RateLimitResetCredits`, eligibility, or redemption.
Never retain or log redemption handle IDs. Read-only inventory decoder/status
tests are allowed; consume methods, HTTP reset routes, and SSH reset executions
remain forbidden even against fakes. Never enable live provider test flags.
CLI JSON must preserve unknown additive fields; text uses balances/status, not
quota rings. Stream Deck ignores detail metadata and uses real stable meter IDs,
not invented financial key modes.

Claude and Codex may expose read-only `rate_limit_reset_credits`; `usable_now`
is a nullable boolean (Codex leaves it null). Claude also classifies banked
resets into `kinds` (`session`, `weekly`, `fable`, `full`) with per-kind counts,
usable state, refills, expiry, and the upstream label of the grant each kind
would spend next; an unrecognized upstream grant type is counted but never
selected or usable, and Codex `kinds` stays null. Claude usage polling uses one `GET /api/oauth/usage?cedar_ember=1` per attempt, starts three minutes
apart, and adapts that spacing between three and fifteen minutes from usage 429s
and repeated readings; a 429 without a usable `Retry-After` waits the learned
spacing. Claude requests identify as the installed CLI version when
`~/.local/bin/claude` resolves to a newer version, otherwise the pinned
`2.1.306` identity.

Claude's confirmed reset uses token-bound account/organization identity and a
fresh banked-status GET, selects a grant by requested kind and time, and refuses
a kind-less request when more than one kind has resets available. Consume
methods, HTTP reset routes, and SSH reset forwarding must never be executed in
tests, including against fakes: banked resets have real value. Keep their safety
tests skip-only and never enable live provider tests for validation.

The Go server owns one explicit, one-shot automatic reset authorization per
provider ("use automatically at limit"), stored under the default config
directory's `reset-automation/` directory instead of desktop memory so it
survives app and server restarts. Arming is allowed only from an urgent reading
with banked resets; the server evaluates the authorization after completed polls
and spends at most once through the same cross-provider reset gate as a manual
reset. The automatic `PUT`/`DELETE` routes, their SSH forwards, and the firing
path are never executed in tests, including against fakes; their safety tests
stay skip-only. The state directory is independent of `--config`, address,
bearer token, and installation generation, and stores only the account
fingerprint, weekly window, and allowed kinds.

Official packages use strict schema 1 manifests and immutable generations under
the current-user Headroom root. Public acquisition is available only to a
trusted native per-user install. Capture, explicit-config, source, and
system-managed sessions make no public update requests. Restart apply uses a
two-way acknowledgement/commit, exact process identity, readiness, rollback, and
durable recovery. Rollback and recovery relaunch the previous app through the
transaction's `ready.json`, the only readiness file shipped CLIs write. Before an
apply that includes a managed `serve` prepares anything, the staged candidate
runs `serve --check-config` with the receipt's arguments, approved environment,
and working directory (candidates older than 3.6.0 skip it); a rejection aborts
with the server's first error line and stops nothing. Readiness failures report
the real exit status, and a supervised restart stops waiting as soon as
`headroom.service` fails. Do not add a second archive validator outside the Go manager.
Headroom package archives are validated only by the manager's existing validator
(`contract/archive.go`); Google's single-file `agy` artifact has its own bounded
extractor in `internal/providertool`, also inside the manager.
External desktop installers use manager-owned activation and coordinate healthy
live reinstalls before changing install state. Keep the `reinstall` and
`restart-server` IPC requests separate from the managed CLI's `update` request:
the reinstall request's private bootstrap observer is not an exit participant.
Pin the prior state, transaction nonce, and exact generation; a lost reply never
permits a direct fallback install or a duplicate request. Complete platform
integration before fresh activation, and preserve `ready`, `skipped`,
`restart_required`, and `unconfirmed` as distinct outcomes. macOS framework
links are the only archive symlinks allowed: they must be manifest-listed and
resolve within the same packaged framework. Mac payloads use
Headroom.app/Contents/MacOS; the stable Finder launcher is
~/Applications/Headroom.app and managed generations live under
~/Library/Application Support/Headroom. Login startup writes only the owned
LaunchAgent plist for the next login; do not bootstrap or bootout the current
app when changing that preference. Preserve Apple framework structure for code
signing. Ad-hoc signatures are not Developer ID signing or notarization.

## Release and version rules

One stable SemVer without a leading `v` flows through the desktop, launcher,
manager, server, helper, package filenames, manifests, and release tag. Build
metadata is preserved. Numeric components are separately derived for PE and
.NET assembly versions and may not exceed 65534.

The reusable package workflow builds Windows x64, Windows ARM64, Linux x86_64,
and macOS x86_64/ARM64 (deployment target 14.4) with Qt 6.12.0 LTS. CI pins
aqtinstall master at `076e1659807d0b362a3ed684d54c2e9c775eb9c7` until a released
aqtinstall supports Qt 6.11+. It verifies the exact packages on native runners, runs the
legacy harness and server Go/race/vet/build/Docker gates, and assembles five
desktop packages, six CLI packages, legacy/full/CLI release manifests, six standalone servers, both installers,
and `SHA256SUMS`. PR workflows have read-only contents permission and never
publish. Merges to `main` do not release automatically: the `Release` workflow
must be deliberately dispatched on `main`. After dispatch, version resolution,
native package validation, tag creation, and publication are automated. The
release resolver is read-only; only the final gated job may create or verify the
tag at the initiating commit and publish. Historical v1.x release records and
tags remain, but their binary assets were retired after v2.0.0. Never publish a
tag or release during local validation. The server, manager, and desktop parts
of the Antigravity CLI install ship in the same release: the server reports the
`headroom providers install antigravity` and
`headroom providers login antigravity` commands, which exist only with the
manager part. Do not dispatch a release while only some of them are on `main`.

The `Release` resolver derives the next tag and the release notes from
Conventional Commit headers on `main` since the previous tag, via
`mathieudutour/github-tag-action`: `feat` bumps minor; `fix`, `perf`, and
`revert` bump patch; a `BREAKING CHANGE:` note bumps major; any other type
falls back to the patch default. Squash-merge PRs with a
`type(scope): summary (#PR)` subject, using an existing scope such as `desktop`,
`server`, `claude`, or `manager`, and a short prose body instead of the
branch's commit list. Never write `BREAKING CHANGE` in a body unless the release
is intentionally major. The `PR title` workflow (`.github/workflows/pr-title.yml`)
checks that header and lists the allowed scopes; add one there only when none fits.

Workflows pin every action to a full commit SHA with its release as a trailing
comment, and call this repository's reusable workflows with `$/` self-repository
references. Checkouts set `persist-credentials: false` except in the release
publish job, which pushes the tag. zizmor (`.github/workflows/zizmor.yml`, with
ignores in `.github/zizmor.yml`) audits workflow changes and runs weekly.
Renovate (`.github/renovate.json`) proposes pin and dependency updates weekly
once a release is seven days old, and security fixes sooner. It groups Go
toolchain references, leaves runner images alone, skips the pinned
`proper-lockfile` fixture, and auto-merges nothing.

Both Go modules keep `go 1.25.0` as their minimum language version, so a
toolchain update doesn't change Go's GODEBUG behavior defaults, and name the
build Go in a `toolchain` line. Every CI `setup-go` reads that line from `go.mod`,
and the Docker build image uses the same Go release; Renovate updates them
together. The CLI package baseline is derived from the build Go. Go 1.27 needs
macOS 13 or later, which CLI packages therefore require. govulncheck
(`.github/workflows/govulncheck.yml`) checks both modules for Linux, Windows, and
macOS on Go changes and weekly; Renovate updates its version through the
workflow's `# renovate:` comment.

The published v2.0.0 updater predates the repository rename and rejects the old
GitHub API endpoint's redirect. The first post-rename release must tell v2.0.0
users to rerun a current external installer once; builds after v2.0.0 use the
canonical release endpoint.

Qt notices come from the hash-pinned official 6.12.0 source archives recorded in
`packaging/qt-sources-6.12.0.json`. Preserve referenced notices and license texts,
label the module-source inventory as a conservative superset rather than an
exact binary SBOM, and record optional installed-kit SPDX SBOMs when present.

## Verification

During development, run focused tests for the changed behavior and its adjacent
contracts. Use `GOMAXPROCS=2` and `go test -p 2` or CMake `--parallel 2` on a
resource-limited machine. Do not run the full suite unless explicitly requested;
the package CI matrix owns comprehensive and native-platform validation. The
[package guide](packaging/README.md#focused-installation-checks) lists the fast
installation and activation checks.

Credential write-back has two opt-in lock fixtures (documented at the top of
each test file): `HEADROOM_PROPER_LOCKFILE_FIXTURE=1` runs Headroom's Claude Code
lock against the pinned `proper-lockfile` package after `npm ci --ignore-scripts`
in `server/internal/providers/claude/testdata/lockfile-interop`, and
`HEADROOM_WSL_LOCK_FIXTURE=1` runs a Windows test binary from WSL against a
`\\wsl.localhost` directory. `HEADROOM_OPENCODE_DB=<path>` runs the OpenCode Go
contract test against a database a real OpenCode CLI created in a throwaway
profile; `.github/workflows/opencode-contract.yml` runs it weekly against the
`latest` and `dev` CLIs. From WSL, native Windows tests run as
`GOOS=windows go test -c -o /mnt/c/<temp dir>/pkg.test.exe ./internal/<pkg>` and
then the `.exe`. Claude tests' `TestMain` keeps discovery away from the real WSL
home and user profile; keep new tests on temp paths.

The complete CI verification inventory, from the repository root:

```bash
zizmor .github/workflows/

cmake -S clients/desktop -B clients/desktop/build -G Ninja -DCMAKE_BUILD_TYPE=Release
cmake --build clients/desktop/build --parallel
ctest --test-dir clients/desktop/build --output-on-failure -E headroom-reset-prohibited-tests

python3 -m unittest discover -s packaging/tests -p 'test_*.py'
bash packaging/tests/test-install-download.sh

cd packaging/headroom-manager
go test -skip 'CodexResetEndpoint|ConsumeResetCredit|Reset' ./...
go vet ./...
go build ./...
go test -race -shuffle=on -count=1 -skip 'CodexResetEndpoint|ConsumeResetCredit|Reset' ./...
go run golang.org/x/vuln/cmd/govulncheck@latest ./...

cd ../../server
go test -skip 'CodexResetEndpoint|ClaudeResetEndpoint|ConsumeResetCredit' ./...
go vet ./...
go build ./...
go test -race -shuffle=on -count=1 -skip 'CodexResetEndpoint|ClaudeResetEndpoint|ConsumeResetCredit' ./...
go run golang.org/x/vuln/cmd/govulncheck@latest ./...

cd ..
dotnet build clients/windows/ClaudeUsageWidget.csproj -c Release -r win-x64
dotnet run --project tests/windows/ServerProcessManagerTests.csproj -c Release
```

Cross-check the manager on both Windows targets:

```bash
cd packaging/headroom-manager
GOOS=windows GOARCH=amd64 go test -c ./contract
GOOS=windows GOARCH=arm64 go test -c ./contract
```

Native UI, installer, package and transaction behavior requires the matching CI
runner. Docker validation is cache-only in CI; do not claim local Docker runtime
validation unless it actually ran.

## Documentation and data safety

Derive flags, environment variables, YAML keys, provider defaults, paths,
release names, and API fields from source. Do not claim a Home Assistant add-on
exists; only `docs/home-assistant.md` REST sensor configuration exists. State
activation outcomes honestly: healthy coordinated reinstalls restart the desktop,
while skipped or non-ready outcomes may require a manual launch or restart. Never
equate an installation on disk with a running generation. Keep bearer tokens, provider credentials,
browser cookies, URLs containing secrets, and live account output redacted.
Never stage `.omo/**`; it contains task-local caches and evidence only.

The optional `packaging/tests/ssh_server_smoke.py` requires Linux/OpenSSH and
uses disposable test keys and a provider-disabled backend. It reserves the
current account's fixed SSH socket and refuses to run if that socket exists.
Never run it against an account already serving SSH access or reuse live keys.

The optional `packaging/tests/cli_systemd_smoke.py` requires Linux with a working
current-user systemd bus and refuses any existing `headroom.service` unit. It
uses a disposable provider-disabled installation and a temporary runtime unit
link, runs a real repair/restart, then stops the unit and removes that link. Never
run it against an account already using the fixed unit. Linux CLI CI runs it on
an isolated runner account.

The optional `packaging/tests/cli_upgrade_smoke.py` downloads a published CLI
release, verifies it against that release's manifest, runs its managed `serve`
unsupervised under a temporary home and install root with providers disabled,
and has that release's own updater apply a local candidate in place. Linux CLI
CI runs it from the latest release and from 3.5.0 against a 99.0.0 test build.
