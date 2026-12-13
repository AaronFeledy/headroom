# Headroom in a terminal

The public `headroom` command and desktop app use the same installed package.
Run `headroom` for a live terminal dashboard, or `headroom desktop` to open the
tray app. The terminal shows provider meters, used and remaining allowance,
reset countdowns, estimated pace, period markers, and warning tiers.

```sh
headroom                         # live dashboard in a terminal
headroom --once                  # one snapshot
headroom --plain                 # one snapshot without color or cursor controls
headroom --json                  # API JSON, once even in a terminal
headroom --watch --json          # newline-delimited snapshots until interrupted
headroom --weekly-only           # weekly meters only
headroom --ssh usageuser@server.example
headroom --url https://usage.example
headroom serve --config /path/to/config.yaml
headroom serve --check-config     # validate the server config and exit
headroom accounts add claude work --label Work
headroom accounts list --json
headroom accounts remove claude work
headroom providers list
headroom providers disable cursor
headroom update
headroom version
```

Redirected output prints once unless `--watch` is supplied. `NO_COLOR` disables
color; `TERM=dumb` disables automatic live refresh and cursor controls. Live
mode retries after an outage and keeps the last successful readings with an
offline label. Before the first successful response it shows an unavailable
state. It never invents usage.

The live terminal dashboard can send one look at startup. This lets the
server read Muse sooner if eligible, without polling other providers or
waiting for the look to finish before displaying usage. Piped output,
`TERM=dumb`, `--once`, `--plain`, and JSON output (including `--watch --json`)
never send a look.

With no explicit address, the CLI first asks the running desktop for its
read-only snapshot, preserving the desktop's selected connection and provider
order. If no desktop is running, it reads `http://127.0.0.1:7823`. It does not
start a server just to display usage. `headroom serve` starts the server
explicitly. Explicit `--ssh` or `--url` options override discovery.

The terminal uses the server’s warning level when available. With older
servers, it computes the same tiers using pressure relative to the remaining
window, capacity guards near the limit, and lower exit thresholds to avoid
flickering between tiers. Period lengths remain estimates when the API provides
only a reset timestamp. Claude's banked resets are named by kind when the counts
add up, for example `3 banked resets (1 weekly, 2 Fable)`; otherwise the
dashboard prints only the count. Positive banked-reset counts from Claude or
ChatGPT are read-only metadata; the CLI never consumes them. `--json` passes the
additive `kinds` array through unchanged. Claude's `usable_now` signal is
separate from its available count and does not trigger an automatic action.

When the server reports an armed `reset_automation`, the dashboard prints one
extra line under the banked-reset line, for example
`automatic reset set until Resets in 2d 4h`, falling back to
`automatic reset set` when no window is reported. The CLI only displays this
state: `--json` passes the field through unchanged, and the CLI never arms,
cancels, or redeems anything.

## Check quota before a job

`headroom guard chatgpt weekly 20` succeeds when at least 20% remains.
Use `headroom guard --max-age 30m claude:work session 10` for an extra account.
Use the meter `id` from `headroom --json` and the provider name in the API
(`chatgpt` also selects `Codex`). Put options before the three arguments.

The command reads one cached snapshot with the dashboard's desktop, localhost,
`--url` or `--ssh` selection. It never starts a server or requests fresh usage.
Exit 0 means enough quota, 4 means below the minimum, and 3 means unknown.
Missing, expired, failed, status-only and offline readings are unknown, as are
readings without a fetch time or older than `--max-age` (default 15 minutes).
Invalid destinations, invalid token settings and rejected HTTP credentials
exit 1. Treat other nonzero exits as errors.

## Extra Claude accounts

`headroom accounts` manages extra Claude accounts in this computer's server
configuration. Run it as the server's user, on the server's computer; for a WSL
server, run it inside WSL.

```text
headroom accounts list [--config PATH] [--json]
headroom accounts add claude <id> [--label LABEL] [--config-dir DIR] [--config PATH]
headroom accounts login claude <id> [--config PATH]
headroom accounts set claude <id> [--label LABEL] [--enable | --disable] [--config PATH]
headroom accounts remove claude <id> [--config PATH]
```

`add` signs the account in with `claude auth login` in its own Claude Code config
directory (`~/.claude-<id>` unless `--config-dir` is given), skipping the login
when that directory already has a readable sign-in, then adds the account.
`login` signs an existing account in again; the server reads the new sign-in on
its next poll. Without `--config`, the commands use the configuration of the
running managed `headroom serve`, or the default config path when none is
running.

After `add`, `set`, or `remove`, the command restarts the server when Headroom
started it for that file: your user's `headroom.service`, or the desktop app's
bundled Local-mode server. If that server fails to start with the change, the
change is undone. When no restart is performed, the command prints the restart
step. `remove` leaves the account's Claude Code sign-in in place. `list --json`
is stable for scripts and agents: `config_path` plus an `accounts` array of
`id`, `label`, `enabled`, `config_dir`, and `sign_in` (`state`, `source_kind`,
`source_name`). See
[multiple Claude accounts](../server/README.md#multiple-claude-accounts) for the
configuration rules.

## Providers

Run `headroom providers` as the server's user on the server's computer (inside
WSL for a WSL server). It edits the local config, not a remote server's API.

```text
headroom providers list [--config PATH]
headroom providers enable <id> [--accept-terms] [--install-cli | --no-install-cli] [--config PATH]
headroom providers disable <id> [--config PATH]
headroom providers install <id> [--yes]
headroom providers uninstall <id>
headroom providers login <id>
```

`list` shows the effective config, not the running server's state. Without
`--config`, these commands use the running managed server's config or the
default config when none is running. As with `headroom accounts`, resolving
the config path may first migrate a legacy config location.
An environment override shown in the list prevents changing that provider.
Antigravity and Muse are opt-in. `headroom providers enable antigravity` needs
no terms flag; see
[what enabling it involves](../server/README.md#muse-code-and-antigravity) and
[the Antigravity CLI](#the-antigravity-cli) below for `install`, `uninstall`,
and `login`.
Enabling Muse prints a notice: read it and its links before re-running the
command with `--accept-terms`. Disabling `claude` leaves any extra
Claude accounts enabled.

If you downgrade the server to v3.7.x or earlier, it won't start with `enabled: true`
for Muse Code, Antigravity, or Muse. Turn those providers off before downgrading.

After saving a change, the CLI applies the same restart and rollback policy
as `headroom accounts`. If it cannot restart the server, it prints the
restart step. Repeating a command for an already saved setting does not
restart the server.

Before disabling Claude or ChatGPT, the CLI checks its own environment's
automatic-reset state once, read-only. An armed authorization, a spend still
in progress, or unreadable state blocks the edit. The CLI never arms, cancels,
or redeems a reset. A running server can use a different state directory or
arm a reset after the check. Every permitted disable therefore ends with a
warning to cancel any armed reset on the running server first, even when
the config was already off or the CLI restarted the server.

### The Antigravity CLI

Headroom reads Antigravity's limits by running Google's `agy` CLI. If you
already have `agy`, Headroom runs yours and nothing here is needed. If you
don't, Headroom can keep a private copy for you. `install`, `uninstall`, and
`login` act on this computer only, so run them where the server runs, as the
server's user. They take no `--config`, and `antigravity` is the only ID they
accept.

```sh
headroom providers enable antigravity    # offers the download when agy is missing
headroom providers install antigravity   # install the copy, or update it
headroom providers login antigravity     # sign in
headroom providers uninstall antigravity # remove the copy
```

**Turning it on.** When `agy` is missing, `enable antigravity` in a terminal
shows the download notice and asks `Download it now? [y/N]`. Without a terminal
it never downloads unless you pass `--install-cli`, which installs without
asking. `--no-install-cli` skips the question. Either way the provider is still
turned on, and when nothing was installed the command prints:

```text
agy isn't installed. To install Headroom's copy: headroom providers install antigravity
```

If the download fails, Antigravity is still turned on; the command ends with an
error that gives the reason and the same `install` command to try again. Where
Google publishes no `agy` for the computer, the command says so and turns the
provider on without a copy.

**Installing and updating.** `install` first prints what it is about to do, with
the real folder:

```text
Headroom can download Google's official Antigravity CLI (agy), about 320 MB, from storage.googleapis.com and keep a private copy in <folder>. Nothing else on this computer is changed, and agy is not added to your PATH.
```

In a terminal it then asks `Download it now? [y/N]`. In a script, pass `--yes`;
without it the command stops with `Re-run with --yes to download it.` Headroom
downloads Google's unmodified release, checks it against Google's checksum, and
doesn't run it while installing. It ends with one of:

```text
Installed agy <version> in <folder>.
Updated Headroom's copy of agy from <old> to <new>.
Headroom's copy of agy is already the latest release (<version>).
```

followed by `Sign in once: headroom providers login antigravity`. A warning on
standard error means the copy was installed but Headroom couldn't confirm it is
safely on disk. A failed or interrupted download leaves the previous copy as it
was.

`install` is also how you update: run it again to get Google's latest release.
Headroom never checks for updates in the background.

**Your own `agy` comes first.** Headroom looks in `agy`'s usual locations, then
`PATH`, and only then uses its copy. When both exist, `install` ends with
`Headroom uses your own agy at <path> first.`

**Signing in.** `login` starts the `agy` the server would use, yours or
Headroom's copy, with no arguments on your terminal, so you sign in through
`agy` itself. `USAGE_AUTH_TOKEN`, `HEADROOM_AUTH_TOKEN`, and
`HEADROOM_AUTH_TOKEN_FILE` are removed from its environment. For Headroom's copy
only, `agy`'s own auto-update is turned off (`AGY_CLI_DISABLE_AUTO_UPDATE=true`);
your own `agy` runs with your settings. When `agy` exits, the command prints
`Headroom reads Antigravity's limits at its next check.` It doesn't restart the
server or check that the sign-in worked. With no `agy` at all it prints the
`install` command instead.

**Removing the copy.** `uninstall` prints
`Removed Headroom's copy of agy from <folder>.` or
`Headroom has no copy of agy.` It leaves the empty folder and its `install.lock`
file behind, and doesn't touch your own `agy`, your Antigravity sign-in, or the
provider setting; use `headroom providers disable antigravity` for that. On
Linux and macOS the copy's folders are read-only, so deleting them by hand
fails. Use `uninstall`.

**Where the copy lives.** `tools/antigravity/<platform>/` under Headroom's data
folder:

| System | Data folder |
| --- | --- |
| Linux and WSL | `$XDG_DATA_HOME/headroom`, or `~/.local/share/headroom` |
| macOS | `~/Library/Application Support/Headroom` |
| Windows | `%LOCALAPPDATA%\Headroom` |

An absolute `HEADROOM_INSTALL_ROOT` replaces the data folder, as it does in a
managed installation.

Headroom only uses a copy that another user of the computer couldn't replace.
On Linux and macOS, every folder from the filesystem root down to the data
folder must be a real folder, not a link, owned by you or root, and not writable
by group or others (a root-owned sticky folder such as `/tmp` is allowed).
Windows applies the matching rule to each folder's owner and permissions. If a
folder fails, `install` refuses and names it, and the server ignores any copy
already there. On Linux and macOS, fix it and install again:

```sh
chmod go-w <folder>
headroom providers install antigravity
```

## Read-only details and older servers

The compatibility policy keeps provider keys, stable meter IDs, and legacy
`current`/`weekly` headers. Missing structured details retain `detail_text`
fallbacks; missing/null bucket `measurement` retains the older percent/status
heuristic. Explicit `percent` denotes a percent meter; `status` or an unknown
explicit measurement must not produce a percent bar, ring, or pace estimate,
even though legacy numeric `utilization` is still present.

`usage_details` is nullable, additive metadata. Text presentation uses balances
and status for meaningful reported details, not new quota rings. Unknown amounts
are not zero, stale observations are not fresh, restricted grants stay separate
from prepaid funds, and product percentage breakdowns are not summed. Grok reset
inventory is read-only count/validity/expiry information, never a redeemable CLI
action. These details do not change authentication or authorize billing changes.

JSON output preserves unknown additive fields for scripts, including
`usage_details`; consumers should tolerate absent/null sections from older
servers. See the [API contract](../server/README.md#read-only-usage-details) for
observation states and Cursor weekly/legacy selection. The Stream Deck client
ignores detail metadata and continues to use real stable meter IDs; financial
details do not introduce new key modes.

## Connections

SSH uses system OpenSSH, trusted host keys, and key/agent authentication. The
server needs SSH access enabled as described in [SSH setup](ssh.md). The fixed
receiver remains `usage-server --ssh-stdio`; the managed CLI install supplies
that compatibility entry on Linux and macOS. The CLI never falls back from SSH
to HTTP and never requests a password interactively.

Direct remote HTTP(S) authentication reads `HEADROOM_AUTH_TOKEN` from the
environment, or `HEADROOM_AUTH_TOKEN_FILE` on Linux/macOS. A token file must be a
regular file readable only by its owner and contain one nonempty line. Set only
one of those variables. Windows currently supports the environment variable.
Tokens are not command-line arguments. Localhost discovery never sends either
token, and HTTP redirects are rejected. Use HTTPS for a direct remote connection.

HTTPS URLs first use system certificate trust. If verification fails and a token
is configured, the CLI requests a token-keyed nonce proof without sending the
token, verifies that it binds the exact peer certificate, and pins that
certificate for the process lifetime. A changed certificate requires another
successful proof; failure never downgrades HTTPS to HTTP. Explicit HTTP URLs
with a token first try HTTPS on the same host and port, and stop if the proof fails.
The CLI retries the upgrade at most once a minute per connection. Update an
older server, check the token, or use SSH. For authenticated loopback, start
the server with `headroom serve --tls on` or configure a trusted HTTPS endpoint.
Providers needing sign-in show `Run: <command>` or `Sign in: <url>` hints from
the server's `auth` metadata. The text dashboard leaves out providers the server
has never found a sign-in for (`account_presence: "absent"`); when no provider
has one yet, it lists each provider's sign-in command instead. `--json` still
includes every enabled provider.

## Local event hooks

To run a local program when the server detects a change, supply the absolute
path to a trusted executable when starting the server.

```sh
headroom serve --event-hook /home/me/bin/quota-notice
```

The hook runs even with the desktop closed. Headroom starts it directly on
the server machine with no arguments. It supplies `HEADROOM_PROVIDER` (the
provider type, such as `Codex`) and `HEADROOM_EVENTS` (a JSON array of new
decisions). It passes no sign-in data, account IDs, reset handles or inherited
server environment. Use absolute paths inside the program. For example, a
warning might produce this array.

```json
[{"id":"1790856300000000000-00","kind":"quota_low","meter":"weekly","level":2,"boundary":1791030000}]
```

Events include `quota_low`, `quota_reached`, `quota_reset`, `session_restored`,
`unused_allowance`, `banked_changed`, `banked_expiring`, `provider_unavailable`
and `provider_recovered`. Depending on the event, fields include the meter ID,
warning level, boundary in Unix seconds, lead time in hours, or previous and
current counts (omitted counts mean zero). A reset observed ahead of schedule
has `early: true`. These events never spend a banked reset.

Delivery is best effort. The server starts a hook at most once per provider
row per minute, after saving its decision. It skips further batches during
that minute, stops the process tree after five seconds and never retries a
failed hook. Running a hook is optional and disabled by default.

## Install without a desktop

CLI-only packages contain the usage client, server, and package manager without
Qt. They support Windows x64/ARM64, Linux x86_64/ARM64, and macOS 13+ on Intel and
Apple Silicon.

```sh
curl -fsSL https://raw.githubusercontent.com/AaronFeledy/headroom/main/install.sh | sh -s -- --cli
```

On Windows, download the official `install.ps1` and run it with `-CLI`.
Installation does not automatically start a server. Run `headroom serve` with
your existing server configuration. The existing YAML keys, environment
variables, default bind address, and API remain compatible; see the
[server guide](../server/README.md).

The default command location is `~/.local/bin/headroom` on Linux/macOS and
`%LOCALAPPDATA%\Headroom\cli\headroom.exe` on Windows. Add `~/.local/bin` to your
shell's PATH if necessary. The Windows installer adds its CLI directory to the
current user's PATH; open a new terminal after installation.

Existing desktop installations can continue updating through the desktop.
Rerun the updated official installer once to install the public CLI entry and
its PATH integration. Settings and provider configuration are retained. A healthy
running desktop coordinates its own restart during reinstall. The installer
reports any remaining activation step; CLI-only installation still leaves the
server stopped until you start it.

## Updates

`headroom update` uses the same verified packages and transactional updater as
the desktop. On a shared native installation, either entry point updates the
desktop, CLI, and bundled server together. A running desktop coordinates its
own restart; a closed desktop stays closed after a CLI update. CLI-only installs
download CLI-only packages.

Source checkouts, unmanaged binaries, and system-managed installations do not
use public self-update acquisition. Update those with their original deployment
method. A server outside the managed installation is not adopted merely because
it responds on localhost.

With an SSH connection, **About & Updates → Update server** runs the fixed
`headroom update --this-install-only` command on the selected SSH host. Install
the official CLI there and make `headroom` available in that account's SSH PATH.
The remote installation performs its own package verification, restart, and
rollback; the desktop waits for the connected server to report the expected
version before reporting success. Only that remote installation is updated;
Windows/WSL pairing is a separate action described below.

The action requires a normal installed desktop session and SSH key/agent
authentication that permits the update command. A key restricted to the usage
receiver cannot update the server. Headroom does not broaden the key's permissions,
send a bearer token, invoke sudo, or add an update HTTP endpoint. Source, capture,
explicit-config, and system-managed desktop sessions do not run this action.
Progress and authored error summaries appear in desktop diagnostics. If SSH drops
or verification times out, the result is uncertain and the update may still
finish; check the server before retrying. Only health reads are retried
automatically, never the update command.

Direct HTTP(S) connections still need `headroom update` on the server's machine,
or an explicitly paired Windows/WSL installation. An older remote server is
called out in the footer and About/settings view. Version checks use the selected
connection and refresh after reconnecting.

## Linux and WSL automatic server startup

Managed `headroom serve` processes register their exact executable and process
identity with the local updater. An update stops that registered server after
commit and starts the new version before reporting success. The same rule applies
to the fixed **per-user** systemd unit `headroom.service`; arbitrary service names
and system-wide units are not controlled by the updater.

For an official CLI installation at the default path, install the supplied
[headroom.service](../server/deploy/wsl/headroom.service):

```sh
mkdir -p ~/.config/systemd/user
cp server/deploy/wsl/headroom.service ~/.config/systemd/user/headroom.service
systemctl --user daemon-reload
systemctl --user enable --now headroom.service
systemctl --user status headroom.service
```

Run these commands from the checkout containing that sample file, or download
the sample first. Keep your private `config.yaml` and optional `server.env` in
`~/.config/headroom/`. The Unix default config base honors `XDG_CONFIG_HOME`;
adjust the sample paths if it is set. Startup automatically renames the real
legacy directory when the new one is absent and leaves a compatibility symlink.
Existing units referencing the legacy path keep working and may be updated to
the new path. Start the updated server with the existing unit first so migration
completes before changing its `EnvironmentFile` path. Adjust `ExecStart` for a
custom CLI path or config location. Do not rename the unit. `headroom update`
and `headroom accounts` use only the current user's fixed unit and never invoke
sudo.

For startup before login, enable lingering for the service account with
`loginctl enable-linger "$USER"` (your system may require administrator approval).
WSL also needs [systemd enabled](https://learn.microsoft.com/en-us/windows/wsl/systemd).
This unit starts when the distribution starts; it does not launch WSL at Windows
boot or keep the distribution alive on its own. Retain your existing Windows
mechanism for starting WSL.

To migrate the old system-wide `usage-server.service`, stop and disable that
specific unit before enabling the per-user one. Keep any credential-sync timer
that is still needed. If `~/.local/bin/usage-server` is an unmanaged old binary,
move it to a private backup after stopping its service, then rerun the CLI
installer. The installer refuses to overwrite an unrelated compatibility entry.
Existing system-wide deployments can continue using their original deployment
method instead of opting in to managed updates.

## Windows desktop with a WSL server

Install the desktop package on Windows and the CLI-only package in WSL. Associate
them explicitly; a matching hostname or localhost URL does not establish update
ownership. From either installed CLI, specify both public entries and the exact
WSL distribution and user:

```text
headroom pair windows-wsl --windows-entry "C:\Users\Example\AppData\Local\Headroom\cli\headroom.exe" --wsl-distribution Ubuntu --wsl-user usageuser --wsl-entry /home/usageuser/.local/bin/headroom
```

Pairing uses native WSL/Windows process invocation, with no SSH or update HTTP
endpoint. It stores reciprocal private records and transfers only installation
and update metadata. It does not change the desktop's usage connection settings.

After pairing, `headroom update` from either CLI, or **Restart to apply** in the
Windows desktop, verifies the same release for both installations before applying
either. The paired installation applies first; the initiating installation
applies after the other reports the exact target version. Each native updater
retains its own readiness checks and rollback.

There is no atomic rollback across Windows and WSL. If one side updates and the
other fails, a private progress record preserves the exact unfinished target.
Run `headroom update` again to resume. If the paired side's outcome cannot be
verified, use the exact version printed by the error, for example
`headroom update --this-install-only --version 2.1.0` there, then retry the
original command. This stages that release instead of accidentally advancing to
latest. `--this-install-only` explicitly bypasses pairing for recovery; omitting
`--version` still selects the latest compatible release for that installation.

If either side has already advanced past the unfinished version, run
`headroom update --reconcile` on the original initiating installation. This
explicitly chooses the latest common release after verifying both current
installations. It stages both sides before replacing the unfinished progress
record or applying either side, never downgrades, and keeps the old progress if
verification or staging fails. The normal `headroom update` command continues
to preserve the exact unfinished target.

An interrupted pairing handshake is not an active pair. Complete the original
pairing command before using paired updates, or explicitly select
`--this-install-only` to update locally. The desktop retains its downloaded
package when pairing needs attention.

## Build from source

```sh
cd packaging/headroom-manager
go build -o headroom ./cmd/headroom
./headroom --once
./headroom serve --help
```

This builds the public runtime against the shared `server/app` package. Source
builds keep `headroom update` disabled; use Git and rebuild them. The standalone
`server/cmd/usage-server` build remains available for existing deployments.
