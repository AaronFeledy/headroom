# Headroom desktop client

A shared Windows, macOS, and Linux Qt Quick client for the Headroom usage API. It has a
frameless tray popup, system-tray meter, official provider icons, reset
countdowns, pacing warnings, notifications, local-server lifecycle management,
diagnostics, and verified package updates. Windows packages can read supported
Cursor and Grok browser cookies through a separate current-user helper.

## Notification attention

Usage meters entering Warning or Critical still send native desktop notifications.
Desktop updates now use the same notification path when a version is available,
staged for restart, or fails. The notification setting controls both. Repeated
update checks for the same version/state do not notify again; warning transitions
continue to use the existing hysteresis rules.

A cyan dot in the tray icon's upper-right corner means there are unseen
notifications, including alerts from providers other than the one the tray
shows. It remains through usage refreshes, offline states, and the temporary
critical animation. Hovering or opening the tray menu does not clear it.

Opening and activating the dashboard clears unseen notifications automatically
and briefly highlights visible targets in place. Notifications do not insert rows,
resize the footer, change the provider filter, or move the scroll position.
Offscreen targets retain their highlight until scrolled into view during that
opening. Alerts arriving while the dashboard is active follow the same rule;
an open overlay postpones acknowledgement until it closes.

A small dot on the existing footer logo offers recent activity without taking up
more space. Clicking that logo opens a dismissible popover with event details,
including events whose meters disappeared. Only choosing an event changes the
filter or scroll position to reveal its target. Closing or minimizing the dashboard
clears that opening's activity and highlights, preventing replay on the next
opening. Native notification clicks open the dashboard on the Qt and Windows
stable-tray paths.

Changes in Claude's and ChatGPT's reported banked-reset counts use this same notification path,
with independent baselines for each provider.
The first valid count establishes a baseline. Missing/failed readings do not imply
zero; account or connection changes establish a new baseline. Disabled notifications
still update the baseline, so enabling them does not replay past changes. A decrease
is reported as a count change, without assuming whether a reset expired or was used.

Server-held automatic resets also notify once per new recorded event. The first
event seen on a connection is a baseline; a used reset names its kind, an
inconclusive result asks you to check the provider, failures say no reset was
used, and cancellations explain the reason. A requested event and the user or
manual-reset cancellations stay quiet.

When the counter comes into view, it shows a quick signed delta rising and fading
above it: green for additions and orange for decreases, using the actual difference
(including changes greater than one). At zero, the counter and its spacing leave the layout;
the final decrease still animates as an overlay in the provider header. Like other notifications,
several unseen changes to the same counter retain the latest reported change, and
acknowledged animations do not replay on subsequent openings.

When a previously nonzero meter reports zero more than 15 minutes before its
previously scheduled reset, Headroom sends an informational usage-reset alert through
this same path and highlights the affected meter. This includes resets that keep
the existing window and resets that restart it (or clear its deadline). The old
deadline controls detection, so normal rollovers and resets within 15 minutes of
that deadline stay quiet, even if the provider reports a new future window.
Partial decreases, missing readings, and meters without a known prior reset time
are not treated as early resets. First readings, reauthentication, observed account
or plan changes, and connection changes establish new baselines; disabling
notifications still advances them. Repeated zero readings do not replay alerts.

Headroom also reminds you before value is lost:

- **Banked resets expiring.** When Claude reports a banked reset's expiry, or
  Grok's read-only reset inventory has a currently valid reset with one, Headroom
  notifies 24 hours and again 1 hour before the soonest expiry. Claude reports
  only the earliest expiry for each kind, so the reminder says that a reset
  expires, not how many. ChatGPT doesn't report reset expiry yet.
- **Session used up and available again.** When a 5-hour session meter reaches
  100%, one notification says it is used up, in place of that meter's Critical
  alert. When a later reading shows it below 99.5% within an hour after the old
  reset time, another says it is available again; an early reset of a used-up
  session is reported this way instead of as an early usage reset.
- **Unused weekly allowance.** **Remind me about unused weekly allowance**
  (off by default) notifies 24 hours and 1 hour before a weekly reset while at
  most 75% of the weekly meter is used.

Session and weekly reminders apply to each of Antigravity's group meters separately.

All of these follow the notification setting. Reminders that come due while they
are turned off are recorded without being shown, so turning them on doesn't replay
them. Each fires once per expiry or reset time; a time that moves by up to a minute
counts as the same one.

With a current server, each completed poll updates the shared warning levels
and records reminder decisions. Each desktop still controls native delivery
and acknowledgement. The first snapshot on a connection establishes a
baseline. On resume, the desktop checks the latest alert for each meter
against the current reading before posting. Muting notifications or pinning
a hidden card still advances the desktop's position in the event list.

With older servers the desktop decides reminders locally. It records them beside the
settings file, in `settings.reminders.json` (an explicit `--config name.json` uses
`name.reminders.json`), so restarting doesn't repeat them. The record holds only a
hash of the provider row and account, the meter, the time, and which reminders
were handled, and is owner-only on Linux and macOS. An unreadable record is
replaced, and a record from a newer Headroom version is left untouched. A failed
write is reported in diagnostics and retried at the next check. Until a write
succeeds, and while a newer version's record is in place, reminders may repeat
after a restart.

Other notification state is session-only and is never written to disk. Unseen events
coalesce by target, with at most 128 targets retained; a fresh warning transition
can notify about the same meter again after acknowledgement.

Each provider card displays reported credit balances (non-monetary provider
credits or USD prepaid balances) in a compact header readout. The desktop tracks
each row's last-viewed balance beside the settings file in
`settings.credits.json` (or `<name>.credits.json` for `--config <name>.json`),
storing only a SHA-256 hash of the connection, row, and unit alongside the last
viewed numeric balance (owner-only on Linux and macOS, read-only if written by a
newer schema). When a balance changes while the window is closed or while the
card is actively visible, the readout pulses in green or orange with a floating
`+#` or `−#` delta animation and advances the saved baseline once seen.

## Build and run

Requires CMake 3.25+, a C++17 compiler, and Qt 6.12+ with Quick, Quick Controls 2,
Widgets, Network, SVG image support, and Test. On Arch / EndeavourOS these come
from `base-devel cmake ninja qt6-base qt6-declarative qt6-svg` (plus
`qt6-wayland` for a Wayland session), provided the distro supplies Qt 6.12+.
Otherwise, select an official Qt 6.12.0 kit with `CMAKE_PREFIX_PATH`.
KDE tray anchoring uses the optional
`kstatusnotifieritem` and `layer-shell-qt` (6.6+) libraries detected by CMake.
Building with those optional packages enables native KDE Wayland tray attachment.
Without LayerShellQt, the client prefers XWayland when available so tray clicks
can position the popup beside the icon. Pure Wayland sessions without that
integration leave window placement to the compositor. Explicit Qt platform
overrides are preserved.

macOS builds target macOS 14.4 or newer and require Qt 6.12 or newer. CMake creates a
menu-bar-only application bundle with the `io.headroom.Headroom` identifier.

```bash
cmake -S clients/desktop -B clients/desktop/build -G Ninja -DCMAKE_BUILD_TYPE=Release
cmake --build clients/desktop/build
clients/desktop/build/headroom
```

On Windows, run the same configure/build/test flow from a Visual Studio
developer shell whose target architecture matches the installed Qt kit:

```powershell
cmake -S clients/desktop -B clients/desktop/build -G Ninja -DCMAKE_BUILD_TYPE=Release -DHEADROOM_WITH_KDE_TRAY=OFF -DHEADROOM_WITH_LAYER_SHELL=OFF
cmake --build clients/desktop/build --parallel
ctest --test-dir clients/desktop/build --output-on-failure
clients/desktop/build/headroom.exe
```

Use an x64 Qt kit with an x64 developer shell, or the Qt MSVC ARM64 kit with an
ARM64 shell. Set `CMAKE_PREFIX_PATH` or `Qt6_DIR` to that kit if Qt is not
already discoverable in the shell, and add the kit's `bin` directory to `PATH`
when running the source-built app and tests. The exact Qt 6.12.0 native package recipe is in
[headroom-packages.yml](../../.github/workflows/headroom-packages.yml).

On macOS 14.4 or newer, configure with the Qt 6.12.0 kit for the host architecture.
Release packages build separate Apple silicon and Intel bundles:

```bash
cmake -S clients/desktop -B clients/desktop/build -G Ninja \
  -DCMAKE_BUILD_TYPE=Release -DCMAKE_PREFIX_PATH="$HOME/Qt/6.12.0/macos"
cmake --build clients/desktop/build --parallel
ctest --test-dir clients/desktop/build --output-on-failure
open clients/desktop/build/headroom.app
```

Qt 6.12 requires Xcode 16 and the macOS 15 SDK or newer. Re-validate SDK
selection on the native runner when upgrading Xcode or Command Line Tools.
If the default SDK causes a framework lookup failure, select an installed
compatible SDK explicitly. For example, if this SDK is installed:

```bash
cmake -S clients/desktop -B clients/desktop/build \
  -DCMAKE_OSX_SYSROOT=/Library/Developer/CommandLineTools/SDKs/MacOSX15.4.sdk
```

Use the SDK path available in your Xcode or Command Line Tools installation;
this does not change Headroom's macOS 14.4 deployment target.

Mac test builds generate fresh synthetic TLS certificates with the system
`/usr/bin/openssl`. Native CI retains a disposable keychain and
`QT_SSL_USE_TEMPORARY_KEYCHAIN` for synthetic private-key import. Re-validate
this workaround with the Qt 6.12.0 kit and the selected SDK on the native
runner; do not assume older SDK-specific import behavior still applies.
The application uses the Go server's in-memory TLS identity and Apple's native
client verification.

On Linux, install the executable, application-menu entry, and icon for your
user:

```bash
cmake --install clients/desktop/build --prefix "$HOME/.local"
```

Ensure `$HOME/.local/bin` is on your desktop session's PATH. Open **Headroom**
from the application menu. For a custom installation prefix, add its `bin`
directory to PATH as well.

This CMake install is a source installation. Official release packages use the
verified per-user installer and stable launcher described in the repository
[installation guide](../../README.md#install).

## Connect

Windows, macOS, and Linux start in **Local** mode at `http://127.0.0.1:7823`, attaching to
an existing server or starting an adjacent packaged server. Saved connection
settings take precedence. To connect directly, choose **HTTP(S)**, enter the
server's base HTTP(S) address and bearer token, then choose **Save & connect**.
Reverse-proxy path prefixes are supported.

**SSH is recommended for remote connections.** Choose it to reach a Linux or WSL
server using an address such as
`ssh://usageuser@server.example:2222` or an existing SSH alias. SSH mode uses
OpenSSH key/agent authentication and trusted host keys, keeps its settings
separate from the HTTP address/token, and carries usage, version, and credential
requests to the same running backend. The backend must enable SSH access under
the SSH login account. Follow the [SSH setup guide](../../docs/ssh.md). Local stays
the default for a fresh install, saved choices are retained, and SSH never falls
back to HTTP.

Local discovery and attached plain HTTP servers receive no saved bearer tokens
or browser cookies. A bundled server uses a fresh TLS certificate and session
token exchanged through private process pipes. Health, usage, version, and
credential requests all verify that server identity. The session is discarded
when the child exits or connection settings change. To use authentication with
an independently managed server, configure it explicitly in HTTP(S) or SSH
settings; direct browser credential forwarding requires HTTPS.

For direct HTTP connections with a saved token, Headroom tries HTTPS on the same
host and port before reading usage. A separate, unauthenticated nonce/HMAC proof
verifies the server certificate with that token, then saves the HTTPS address and
certificate pin. A failed upgrade blocks the connection. Check the token, update
the server or use SSH. On loopback, enable TLS with `headroom serve --tls on`
if the server requires a token. Headroom retries an upgrade at most once per
minute or when connection settings change. HTTPS never downgrades.
System-trusted HTTPS needs no pin; untrusted HTTPS and certificate rotation use
the same proof. A failed certificate verification blocks the connection. Changing
the address's host or port clears the pin. Settings shows the encryption status.

On Windows, **Share browser sign-ins with the server** is enabled by default.
It covers Cursor, Grok, and, when the server has it enabled, Muse (muse.ai): for
Muse the helper reads only the `hatch_sess` cookie, and only while the server
reports Muse signed out or expired, at most once every five minutes.
Turning it off prevents the helper from reading browser sign-ins. Sharing still
requires HTTPS (system-trusted or token-verified) or SSH; plain HTTP is refused.
New servers supply source-aware sign-in cards: they name the expired CLI, app,
browser, or shared sign-in, show where to sign in, and offer **Copy command** or
**Open cursor.com** or **Open muse.ai** when appropriate. Up to two readability notes explain an
encrypted app sign-in, an encrypted, locked, expired, or unreadable browser source,
or a locked, unreadable, or expired macOS Keychain sign-in. Older servers retain
the existing error message and Cursor sign-in link.

The client polls `GET /api/v1/usage`, the server's current cache. Polling
defaults to 60 seconds and can be adjusted in settings. Requests time out, refuse
redirects, and retain last readings on failure with a visible offline banner.
Empty and malformed responses, expired provider authentication, and rejected
bearer tokens have separate states. Plain network failures retry after 5, 10, 20,
40, 60, 120, 240, and then 300 seconds; rejected tokens, HTTP errors, and
certificate failures keep the slower exponential backoff up to five minutes (or
the configured interval if longer). Normal polling resumes after success. While
the server reports a provider as transiently failed, the cache is reread every
15 seconds (or the configured interval if shorter) for up to five minutes.

Opening the window or tray popup may send a single look signal if the server
reports Muse, at most once every five minutes per connection. This is not a
refresh: it never polls other providers, and the next regular cache read picks
up any new Muse reading.

**Refresh** (the footer button, Ctrl+R, and the tray menu) asks the server to
refetch every provider with an empty-body `POST /api/v1/usage/refresh` over the
selected Local, HTTP(S), or SSH connection, using the same address, token, and
certificate trust as usage reads. A `202` acceptance is not a fresh reading:
Headroom then rereads the cache at 2, 5, 10, 20, 35, and 45 seconds, one request
at a time, and stops early once every provider reports a newer fetch. The server
rate-limits refreshes (normally 15 seconds, longer while every provider is rate
limited); the Refresh control stays disabled for the full returned deadline, and
a `429` answer still reads the cache once.
Servers without the endpoint (HTTP `404`/`405`, or the fixed SSH receiver's
`400 invalid request`) simply reread the cache and show a short notice. The
request is never retried automatically, and SSH never falls back to HTTP.
Startup, reconnection, settings changes, and update checks keep using plain
cache reads.

When a provider fails only temporarily, its card keeps the last successful
meters as a clearly labelled stale reading: muted percentages and bars, the last
known pace text and marker in muted colors, no live warning labels, scheduled
reset times instead of live countdowns, and a **Last successful reading …** line
with the current error (plus last-checked and next-retry timing when the server
reports `fetch_status.diagnostics`; non-stale failed cards that are still signed
in show the same retry timing line). These messages share the provider identity group: they
sit beside the logo/name/plan when that group has room, and below it in the
narrow left column of a wide dashboard. Pacing is frozen from the last
successful desktop snapshot, including its tooltip, and does not advance during
the error or disappear when the old reset time passes. A fresh successful
snapshot restores live pacing. New reset spending and automatic authorization
stay disabled;
known active requests retain an informational management entry, including
cancellation of an armed choice. A reading is reused only while the server reports the failure
as transient or rate limited for the same credential epoch and the provider is
still signed in, or during a backend outage for the connection that produced it.
Sign-in changes, account or source changes, a rejected token or certificate,
provider removal, and connection changes discard it, as does a reading older
than a day. Servers that omit `fetch_status` metadata never show provider-error
stale readings. The raw model behind the CLI bridge, the tray, warning tiers, and
notifications never carries stale data: while the server is unreachable, those
entries report the outage with empty meters.

Configuration is saved atomically beside the server's `config.yaml`:
`${XDG_CONFIG_HOME:-$HOME/.config}/headroom/settings.json` on Linux and macOS,
and `%APPDATA%\Headroom\settings.json` on Windows. A normal launch copies a
previous file once when the new file is absent, without copying backup siblings
or changing the source. Previous locations are
`${XDG_CONFIG_HOME:-$HOME/.config}/Headroom/Headroom/settings.json` on Linux,
`~/Library/Application Support/Headroom/Headroom/settings.json` on macOS, and
`%APPDATA%\Headroom\Headroom\settings.json` on Windows. The copy uses a private
directory (`0700`) and file (`0600`) on Unix and never overwrites a concurrently
created file. On copy failure, the session loads and saves at the previous path;
Open diagnostics shows a controlled notice, not a settings load error.
Single-instance and CLI bridge identity stays on the previous path, which is
only hashed, so old and new generations find the same running app during updates.
Linux and macOS settings and migration backups use owner-only (`0600`)
permissions. Windows uses the current user's roaming application-data directory;
POSIX mode bits are not used as a claim about Windows ACLs. These files contain
the bearer token in plaintext. Tokens never appear in the exposed UI state or error messages. Leave the token
field blank to keep the saved token for the same address. Changing the address
clears the old token unless a new one is entered. Select **Remove saved token** to clear it.

The remote server must accept connections from your machine. The API server's
default bind is loopback; consult [server configuration](../../server/README.md)
for its listen address and mandatory authentication on non-loopback binds.

## Provider ordering and tray

Headroom shows a card only for a provider whose sign-in it found. A provider the
server reports without any sign-in keeps its row in **Settings > Providers** as
**Not found**, with its sign-in command to copy when it has one, instead of
adding a reconnect card.
Open a card's menu and choose **Hide card**, or use **Hide** in
**Settings > Providers**. A signed-out or expired card comes back when that
provider signs in. Any other hidden card stays hidden until you choose **Show**
in Settings, even across app restarts.

A card hidden until you choose **Show** does not post usage alerts, early reset
notices, banked-reset count changes, or reminders on this desktop. Showing it
does not replay those notices. Automatic reset outcomes and app update notices
are unaffected. The settings file stores the two lists separately in
`pinnedHiddenProviders` and `hiddenProviders`.

### Providers in Settings

**Settings > Providers** lists the server's eight built-in providers in their
fixed order, then extra Claude accounts. Each row shows a status: **Connected**,
**Needs sign-in**, **Not found**, **Waiting for a reading** (on, with no reading
yet), or **Off**, with **Hidden** or **Hidden until you sign in** alongside when
applicable. A **Needs sign-in** or **Not found** row shows its sign-in command
with **Copy** when the provider has one. **Open cursor.com** or **Open muse.ai**
appears only when signing in on this computer helps: in Local mode, or when
browser sign-ins are shared with the server. Otherwise the row says where to
sign in instead. A **Not found**,
**Waiting for a reading**, or **Off** row has no card to hide. A saved hide appears
in the separate **Hidden cards not reported by the server** section only if it
has neither a directory entry nor a usage row, with **Show** available even when
disconnected.

The checkbox beside a built-in provider turns it on or off in the server's
config. The change applies at once, without restarting the server, and the box
returns to the server's state if the server refuses. The list says
**Turning a provider on or off applies right away.** because these checkboxes
don't wait for **Save & connect**, and **Cancel** doesn't undo them. Extra
Claude accounts have no checkbox; change them with `headroom accounts`. Over SSH
or HTTP(S) the list notes that **changes apply to everyone using this server**.
Antigravity is off by default but turns on like any other provider. Turning
Muse on first shows the server's terms notice with its links. **Turn on** stays
disabled until you select **I've read this and accept the risk**, and the
acknowledgement is asked for every time. It counts only for the notice it was
given to: if the server's notice changes while it is open, the new text replaces
it and the acknowledgement is asked for again.

When a change can't be made, the row says why:

| Note | Meaning |
| --- | --- |
| Set by `USAGE_PROVIDER_<NAME>_ENABLED` on the server. | The server's environment decides this provider, so its checkbox is disabled. |
| The server couldn't save its config file. Fix its permissions, then try again. | Nothing changed. The checkbox stays available and the next click retries. |
| The server's config changed since it started. Restart the server, then turn it on. | The running server was built from different settings. For Headroom's own Local server the note reads **Quit and reopen Headroom, then turn it on.** |
| Cancel the automatic reset on the *provider* card first. | Claude or ChatGPT has an automatic reset armed, so it can't be turned off. |
| The server couldn't check for an armed automatic reset. Try again. | Nothing changed. |
| The server's config is being changed by something else. Try again. | Nothing changed, and the next click retries. |
| Saved. The server couldn't confirm the change is safely on disk. | The provider changed, but the server couldn't confirm the file write is durable. |

Headroom asks the server about providers only over the bundled Local server, an
attached Local server (without a bearer token), SSH, HTTPS, or HTTP with no
saved token, and only after that connection has delivered a reading. When the
checkboxes are missing, one line explains why:

- **Update the server to turn providers on or off here.** The server predates
  provider settings. Rows, statuses, **Hide**, and **Show** still work.
- **Turning providers on or off needs an encrypted connection. Update the server
  to turn on HTTPS, or connect with SSH.** A saved token is never sent for these
  requests over plain HTTP, and the server refuses them too.
- **Provider settings couldn't be loaded from this server.** The server refused
  or returned an unreadable reply. Reopen Settings to try again.

The list refreshes when Settings opens and after each change, so a change made
from another desktop or the CLI appears the next time Settings opens.

#### Antigravity's CLI (`agy`)

Antigravity's limits come from Google's `agy` CLI on the server's computer. While
Antigravity is on, the server reports whether it found one, and the row adds a
note. *Where* is **on this computer** (Local mode, Headroom's own server or a
server on this operating system), **on the computer running the server** (Local
mode, an attached server on another operating system or one that reports no
platform, such as a Windows desktop attached to a server in WSL), or
**on the server** (SSH and HTTP(S)).

| Server reports | Row shows |
| --- | --- |
| `missing`, install offered | agy isn't installed on this computer. With **Install agy…** |
| `missing` on this computer, no release for its platform | agy isn't installed on this computer. Google doesn't publish it for this computer, so Headroom can't install it. |
| `missing`, not offered, server names the install command | agy isn't installed *where*. To install Headroom's copy, run this there: (on this computer the ending is "run this in a terminal:"), then `headroom providers install antigravity` with **Copy** |
| `missing`, otherwise | agy isn't installed *where*. |
| `managed` (Headroom's private copy) | Using Headroom's copy of agy *version*. (without a version: Using Headroom's copy of agy.) In Local mode **Update** follows when offered. Over SSH or HTTP(S) the line ends "on the server." |
| `present` (your own `agy`) | Nothing extra. |

**Install agy…** and **Update** are offered only when all of these hold:

- Local mode, with Headroom's own server or an attached one, after the
  connection has delivered a reading.
- An official per-user install whose last inspection verified every packaged
  file, `headroom-cli` included, with the `headroom` command registered, and no
  Headroom update in progress.
- The server's platform is this computer's operating system, and the server
  says Google publishes `agy` for it.

Source, explicit-config, and system-managed sessions fail the second test and
show the guidance rows instead. A capture session never asks the server for the
provider list, so it shows no `agy` note. SSH and HTTP(S) servers always get
guidance: the desktop never installs anything on another computer.

Either button first shows what will happen, with **Download and install** (or
**Download update**) and **Cancel**:

> Headroom can download Google's official Antigravity CLI (agy), about 320 MB,
> from storage.googleapis.com and keep a private copy in *folder*. Nothing else
> on this computer is changed, and agy is not added to your PATH.

For an update the text starts **Headroom will check Google for a newer
Antigravity CLI (agy) and download it, about 320 MB,** and continues the same
way. *Folder* is the one the server reported. Confirming starts nothing if the
connection, the server's report, or any condition above has changed since the
text opened, and a connection change closes it.

The row then shows progress with **Cancel**: **Checking Google's release…**,
**Downloading agy…** *n* **of** *m* **MB** (or *n* **MB** when the size is
unknown), **Unpacking…**, and **Finishing…**. A result stays until **Done**, or
**Try again** or **Dismiss** after anything but success:

| Result | Meaning |
| --- | --- |
| Installed agy *version*. The first reading can take a minute or two. | First install, or a repair at the same version. |
| Updated agy to *version*. Headroom uses it at the next reading. | A newer release replaced the copy. |
| agy *version* is already the latest release. | Nothing was downloaded. |
| …Headroom couldn't confirm it is safely on disk. | Added to either of the first two lines: the copy is in use, but the write couldn't be confirmed durable. |
| Installation cancelled. Nothing was changed. | **Cancel** took effect before the new copy was switched in. |
| Another agy installation is running. Try again when it finishes. | Another install holds the lock, or one started on an earlier connection is still finishing. |
| This server keeps its tools somewhere else, so installing from here wouldn't help. Run the command on the computer running the server. | The helper's folder isn't the one the server reported. |
| Google doesn't publish agy for this computer. | No release for this platform. |
| Couldn't download agy from Google. Check your connection and any proxy, then try again. | The release list or the download couldn't be fetched. |
| Google's release list wasn't in the expected format, so nothing was installed. Update Headroom, then try again. | |
| The download didn't match Google's checksum, so nothing was installed. Try again. | |
| The download wasn't the expected agy package, so nothing was installed. | |
| Not enough free disk space. Installing agy needs about 1.3 GB free. | |
| Headroom's tools folder, or a folder above it, can be changed by another user or isn't a regular folder, so nothing was installed. Run headroom providers install antigravity in a terminal to see which folder. | The CLI names the folder; the desktop doesn't. |
| Couldn't write to Headroom's tools folder. Check its permissions and free space, then try again. | |
| agy wasn't installed. Nothing was changed. Try again. | Any other failure. A failure never replaces a copy that was already installed. |
| The installer stopped before reporting a result, so the outcome is unknown. Headroom is checking whether agy is installed. | The helper ended without a final line, sent something outside its protocol, was stopped 3 seconds after an unanswered **Cancel**, or ran past 50 minutes. Headroom asks the server again and never claims nothing changed. |

After a success Headroom reloads the provider list and asks for a reading; if a
reading is already in progress or refreshes are briefly rate limited, it asks
once as soon as that allows. After any other result it reloads the list only.
Following a first install the row becomes **Not found**, **Needs sign-in** with
`headroom providers login antigravity` to copy, or **Connected** when an `agy`
sign-in already exists. The first reading can take a minute or two. After an
update the previous reading stays until the server's next Antigravity run. A
provider list that was already loading when the installer finished was answered
before the switch, so Headroom loads it again afterwards and only that later
answer counts. If it still reports `missing` after a success, the note reads
**agy was installed on this computer, but this server doesn't see it. It may be
running somewhere else.**

An install belongs to the connection it was confirmed on. Switch servers while
it runs and the helper finishes unseen: the new connection's row shows no
progress, and the completion triggers no reload, reading, or note.

The desktop does the work by running the adjacent `headroom-cli` with a private
machine-readable protocol, the same installer as `headroom providers install
antigravity`. It never starts `agy`, and has no button to remove the copy or to
sign in; use `headroom providers uninstall antigravity` and
`headroom providers login antigravity`. Every line above is the desktop's own.
The helper's text is never shown or logged, and diagnostics record only those
desktop-written lines. **Copy** is offered for an install command only when the
server sends exactly `headroom providers install antigravity` for Antigravity,
and the desktop copies its own constant, never the server's bytes. Quitting
during an install closes the helper's input, which cancels it, and waits up to
3 seconds for it to stop.

### When no card is visible

| Dashboard says | When | Action |
| --- | --- | --- |
| Checking your providers | The server reports no providers and hasn't answered yet for its provider settings | None |
| No providers enabled | The server reports no providers and its provider settings can't be read, as with an older server | Opens Settings |
| No providers are turned on | Every built-in provider is off | **Manage providers** |
| Getting the first reading | Every provider that is on is still waiting for its first reading | **Manage providers** |
| No AI accounts found yet | At least one **Not found** row isn't hidden. Each is listed with its sign-in command when it has one, and with **Open cursor.com** or **Open muse.ai** when signing in on this computer helps. A row with neither says where to sign in (`on this computer`, or `on the server` when you are not using Local mode). **N more are off** and **N hidden · Show in Settings** appear when they apply | **Manage providers** |
| All cards are hidden | No **Not found** row is listed, and every card that could show is hidden | **Show cards in Settings** |

**Manage providers**, **Show cards in Settings**, and **N hidden · Show in
Settings** open Settings at **Providers**.

Provider meters are the first content in the popup. A compact sticky footer
contains provider filtering, Refresh, connection status, and Settings, keeping
controls available while the meters scroll. Providers occupy full-width rows. Meters share the available width and wrap
within their row on smaller windows. In the stacked layout, the first meter
always spans the full width, with remaining meters below it; the final meter
fills any remaining columns. All providers use the same meter colors, with
warning colors reserved for high usage and over-pace indicators. Hovering a
provider highlights its border while preserving contrast with the meter tracks.
Drag a provider panel onto another panel. Drop in the upper half to insert
before it, or the lower half to insert after it. A line marks the insertion point.
Rows read top to bottom, and the full order is saved across restarts and polls.
Right-click a provider icon or title to move a provider directly to the top.
Orders are local to each client, and the default order is Claude, ChatGPT,
Cursor, Grok, OpenCode Go, Muse Code, Antigravity, then Muse. The provider shown
in the tray has a subtle glow on its card.

In **Settings**, set **Usage meters** to **Used** (the default) or
**Remaining**. You can also right-click a meter or its percentage and select
the other display mode. This saves the same preference for all cards and the
tray. For example, a meter showing "5% used" switches to "95% left". The bars,
tray ring, pace markers, period notches and pacing details follow the setting.
Warning colors, pace labels, notifications and provider selection stay the same.

By default the first visible provider supplies the tray meter. A provider without usable
data then produces an unknown tray meter instead of silently switching providers.
Set **Tray icon** to **Nearest limit** in Settings to have the tray follow
whichever provider is nearest a limit: the highest shared warning tier first,
then the highest percent used. The ring then shows that provider's meter
closest to its limit, such as Weekly, instead of its first meter. Only fresh
percent meters count. Status-only meters, expired windows, failed providers, and
the labelled stale readings kept during an error never take the tray. To avoid flapping between close providers, the tray
switches only when another provider reaches a higher tier or leads by at least
five percentage points in the same tier. While the server is unreachable, the
tray keeps the provider it was showing. If no provider has a usable meter, the
first visible provider is shown; with no visible cards the tray is idle.

On managed Windows installations, the stable launcher owns the tray icon with a
persistent GUID, so versioned desktop updates keep the same Windows tray identity.
The desktop sends rendered icons and notifications over inherited private pipes;
the helper forwards clicks and physical icon geometry. It exits with its parent
or when its pipe closes, and the desktop stops it before update shutdown. Qt's
tray remains the fallback if the validated helper cannot start. Source and
isolated sessions continue using Qt directly. Users may need to show the new
stable icon once when upgrading from an older build; the app never rewrites
Windows tray preferences.

The tray shows its provider's first usage meter, or with **Nearest limit** the
meter closest to its limit, as a ring around a centered provider logo, without
a numeric label. A white tick marks expected pace; a secondary dot shows the
highest warning among that provider's other meters. The tooltip has two lines:
provider, meter, and usage, then reset time and warning level when needed.
Connection errors replace those details with a short status.
When the server cannot be reached, a red X replaces the tray's provider logo.
Offline dashboard cards, the empty connection panel, and the footer divider turn
red while showing the last readings as labelled stale meters. Their normal
appearance returns on recovery.

When the ring or secondary dot enters Critical, the tray briefly catches fire
for four seconds, then flashes slowly for three minutes. Opening or focusing
Headroom, clicking or scrolling the tray, or opening its menu acknowledges the
warning and stops the animation. Hovering also stops it when the desktop exposes
tray hover or icon geometry (Windows and supported X11 trays). KDE/Wayland trays
use the other engagement actions because their protocol does not report hover.
The static warning color remains until usage recovers. Polls and reconnects do
not restart an acknowledged warning; a new transition into Critical can alert
again. Providers the tray isn't showing keep their own Critical episodes, so a
provider that takes over the tray in Critical animates only if it hadn't already
been Critical, and one that recovered off the tray can animate again. A focused
dashboard suppresses the animation.

Click the tray icon to open or hide the frameless dashboard beside it. The popup
stays above ordinary windows and dismisses when focus moves outside the app;
settings and transient menus keep it open. KDE/Wayland uses native activation
coordinates and LayerShellQt placement, accommodating any panel edge and
clamping the popup to the selected monitor. Without a known icon position,
opening from the app menu uses the lower-right of the active screen. There is
no native title bar, minimize/maximize controls, or taskbar entry in tray mode.
The window has softly rounded, transparent corners, including its footer and dialog overlays.
Drag any edge or corner to resize the window. Headroom remembers the selected
dimensions in its existing settings file and reuses them when the popup is
reopened or the app is launched again. Restored sizes are constrained to
460 × 420 logical pixels where the screen permits, an absolute 1600 × 1200
ceiling, and the current screen's available area with a 24-pixel margin on every
side. This keeps every edge reachable after display, resolution, or scale changes.
Use **Quit Headroom** from the tray menu or Ctrl+Q to exit. A second launch in the
same user and configuration scope opens the existing popup. An explicit `--config`
path uses its own instance scope and never imports or changes the normal profile.
`--background` starts hidden when a system tray is available.
On desktops without a tray, the frameless app opens as a regular window and
closing it exits normally.

Notifications fire on upward transitions into Warning or Critical, once per
transition. They can be disabled in settings. The client
preserves every API bucket (up to the contract's 12 per provider), including
model-specific and billable meters. Status-only on-demand buckets are labeled
without an invented percentage.

Keyboard shortcuts: **Ctrl+R** refreshes, **Ctrl+,** opens settings, **Ctrl+Q** quits,
and **Escape** closes an open overlay, or hides the window to the tray when one is available.
On macOS, Qt maps those Control shortcuts to the standard Command key.

## Read-only provider details and compatibility

Open **Details** to see the remaining allowance over the current window.
The solid line tracks readings. The dashed diagonal shows even use through
the reset. An orange projection appears when the observed rate would use up
the allowance before reset. It needs at least three observations spanning
ten minutes. The estimate can move as usage changes. Charts require a
server that supplies history and at least two readings in the window.

The display policy is to show known, meaningful provider metadata alongside the
existing meters, not invent extra quotas. Additive `usage_details` can describe
plans, quota availability, monetary balances/caps, restricted grants, product
breakdowns, and Grok reset inventory. Unknown values stay unknown; explicit zero
and known-empty results are not missing readings. Stale sections keep their
observation time and must not appear fresh. Missing structured details preserve
the legacy `detail_text` fallback and older bucket/header payloads.

Reported dollar balances are separate from provider credits. Restricted grants
retain their individual expiry and scope rather than being added to prepaid
balance. Product percentages are a reported breakdown, not independent quota
bars or a sum. A reported shared pool describes only its own row; Cursor Grok
Bot and standalone Grok remain separate without explicit cross-provider proof.
Grok reset inventory shows count/validity/expiry only, with no redemption action;
it is not Claude's or ChatGPT's `rate_limit_reset_credits` control.

Explicit bucket `measurement: "percent"` permits percent presentation;
`"status"` or an unrecognized explicit value suppresses percent bars, rings,
and pace. Missing/null measurement keeps the legacy heuristic, including
status-only on-demand rows. Numeric `utilization` remains in the API for older
clients, but must not turn a balance or unknown measurement into a percent.
See the [server contract](../../server/README.md#read-only-usage-details) for
nullable fields, observation states, and provider selection rules. These details
do not add sign-in settings or change authentication and reset permissions.

## Desktop settings and diagnostics

**Start Headroom when I sign in** enables an XDG autostart entry on Linux or the
current user's `Headroom` Run entry on Windows, launching the quoted executable
with `--background`. On macOS it atomically manages the owner-only
`~/Library/LaunchAgents/io.headroom.Headroom.plist` entry for the next login.
This toggle is disabled in capture
and isolated-config modes. On the first normal Windows launch, Headroom imports
schemas 0–3 from `%APPDATA%\ClaudeUsageWidget\settings.json` only when neither
the new nor previous Headroom settings file exists. The legacy file remains
untouched and a create-once backup is kept beside the new settings. Imported empty
API addresses retain local mode. Local mode probes and attaches to a compatible
server on `127.0.0.1:7823`,
or starts an adjacent bundled `usage-server` executable with bounded readiness and
restart handling. Headroom stops only a server process that it started.

When `headroom accounts` adds, changes, or removes an extra Claude account, it
asks a running desktop to restart its bundled server so account cards update
without reopening Headroom. The desktop restarts only its own Local-mode child
reading the edited config file, and only when no update is in progress. An
attached, SSH, or HTTP(S) server is never restarted, and capture and
isolated-config sessions do not accept the request.

Settings shows the app version and checks the configured server's authenticated
health/version endpoint. Official per-user packages perform one delayed startup
check and automatically download, verify, and stage a newer matching Headroom
bundle without sending the backend bearer token. The settings panel also supports
manual checks, staging, and exact-version repair when a trusted install is
missing its server or Windows credential helper. **Restart to apply** revalidates
the stage, switches to a new immutable generation, accepts readiness only from
the expected process, and rolls back if startup fails. An interrupted switch is
recovered on the next launch. Source builds use the installed source update
guide, while system-managed builds defer to their package manager and never
write into a per-user package installation. Capture and explicit-config sessions
cannot check or download public releases.

The sticky footer shows a purple update indicator when a package is available,
downloading, staged for restart, or applying; failures show an amber attention
indicator. Compact windows place it above the footer controls. Clicking the
indicator opens and focuses **About & Updates**, where the installed and available
versions, release notes, and existing update actions are shown. A separate
**Server update available** indicator retains the remote server version guidance;
it never starts a server update merely by opening settings. Routine checks and
current, paused, source, or system-managed installations do not show a desktop
update pill. The indicators do not change startup checks, downloads, or restart
consent.

The legacy WinForms updater cannot install a Headroom package. Existing users
run the Headroom installer once, then the settings import and startup migration
take place on the first normal launch. See the
[upgrade guide](../../docs/upgrading-to-headroom.md) for the complete transition
and rollback steps.

Rerunning an external installer stages the verified package before changing the
active generation. A healthy running managed desktop coordinates its own restart
through the same acknowledgement, commit, and rollback flow as an in-app update,
including a reinstall of the same version. Busy or declined requests leave the
running installation unchanged. A lost acknowledgement is reported as uncertain;
the installer never submits a second installation to compensate.

Fresh installs finish their application-menu or Finder integration before launch.
The installer reports whether the selected generation is running, launch was
skipped, a verified older generation needs a restart, or startup could not be
confirmed. Follow that outcome's instructions; a manual quit and reopen is needed
only when an older generation remains running. `--no-launch` / `-NoLaunch` preserves
the current process and skips automatic activation.

**Open diagnostics** shows the last 500 events in this session, with UTC times,
categories, Copy log, and Clear. Provider events show each actual attempt once,
including request category, HTTP status, next attempt, and provider-directed or
fallback cooldowns when the server supports them. Successful usage can coexist
with an auxiliary-request cooldown. Reading the same cached attempt does not
create another provider event. Copied logs include the desktop version, PID,
connection mode, and cache-refresh interval.

Only controlled connection/settings/tier summaries and bounded provider metadata
are recorded, never raw requests, response bodies, tokens, URLs, account details,
or credential epochs. Nothing is written to a log file by this console. The
server separately records provider-attempt events in its normal service log.

## Verification

`--config PATH` selects an alternate settings file. Screenshot capture does not
start or poll a backend, so an empty isolated configuration renders the
disconnected setup interface without exposing live readings.

```bash
ctest --test-dir clients/desktop/build --output-on-failure
QT_QPA_PLATFORM=offscreen QT_QUICK_BACKEND=software \
  clients/desktop/build/headroom --config /tmp/headroom-settings.json \
  --screenshot /tmp/headroom.png
```

Tests cover API parsing, legacy bucket fallback, URL handling, authenticated
requests, secret-free localhost discovery, offline data retention, settings
permissions, order persistence, and actual pointer-driven drag and drop in the
QML window. Tests bind a loopback socket and need permission to do so. UI tests
render the desktop, settings, and
compact views with Qt's software renderer. Desktop tray integration still
requires a real desktop session.

Provider assets and their sources are documented in
[the shared icon directory](../shared/provider-icons/README.md). Muse Code has
no bundled icon, so its card shows none.

## Pacing

Every measured usage bar includes a pale marker at its estimated expected usage:
`100 × elapsed time / window length`, or 100 minus that when meters show the
allowance left. The text compares actual usage with that
baseline as time ahead of or behind steady spending: the percentage-point
difference multiplied by the window length. For example, ten points ahead is
30 minutes in a five-hour session or 16 hours 48 minutes in a weekly window.
Labels use minutes, hours/minutes, or days/hours; differences under one minute
show On pace. Ahead is orange and behind is cyan, with critical warning colors
retained. Hover the bar or comparison for usage percentages, the percentage-point
difference, and an explanation. This is a budget comparison, not a prediction of
when the allowance will run out.
The marker advances on the client's 30-second clock, including between polls.

Hover a reset countdown to see its local date and time. Tooltips use Today,
Tomorrow, or the full weekday for two through six calendar days ahead. Seven or
more calendar days ahead uses an abbreviated weekday and date, so next Monday
never appears as just Monday on a Monday, even when it is less than 168 hours
away. Dates in another year include the year; times follow the system's 12- or
24-hour format. Missing reset timestamps have no date tooltip.

The API can expose a validated `starts_at` with `resets_at`; a reported period
takes precedence over a duration estimate. Without it, the legacy pacing
conventions estimate five hours for Claude/ChatGPT/OpenCode Go/Muse Code/Antigravity
sessions (including Antigravity's `session_<slug>` meters), seven
days for weekly buckets (including model-specific, Grok Bot, and Muse buckets), 30 days
for legacy Cursor billing pools, and the previous calendar month for legacy Grok
credit buckets and OpenCode Go's monthly meter. Grok's primary weekly allowance
uses the weekly window, not a monetary ledger's billing period. Estimates are
not provider-guaranteed forecasts.
A Claude weekly fallback labeled “Weekly” uses seven days even in a session slot.
Meters with no reset, unknown duration, a reset outside the expected window, or
an expired window show “Pace unavailable.” Status-only billing rows have no
percentage or pacing marker. The existing Windows pacing indicators are retained.

## Windows feature comparison

Headroom uses the server's provider names, subtitles, bucket labels, variable
meter counts, status text, and authentication errors. Live accounts may return
different bucket layouts. Both clients retain pacing and provider ordering.
When Claude or ChatGPT reports one or more banked usage resets, Headroom shows the available
count in the provider header. The label turns red only
while that provider's weekly meter is in the shared Critical warning state. The count is read-only, is not a usage
meter, and stays hidden at zero, when unknown, or when that provider is unavailable.
Activate the label to open that provider's usage and reset controls in a browser.

When Claude reports the additive `kinds` breakdown, hovering the count shows each kind and describes
what each kind refills using the visible meter labels, any return of Fable usage
to the weekly limit, and its expiry. When the server names the grant a kind would
spend now, each kind row shows that grant and its expiry, and the chosen kind
repeats them beside the irreversible-spend warning. A kind-aware Claude dialog
asks which kind to use: a sole kind is preselected, while several kinds list
**Any matching reset** first and select it by default. That choice enables the
automatic authorization but leaves **Use now** disabled until one kind is named;
choosing a kind limits the automatic authorization to that kind. A chosen kind
that leaves the reading is cleared, never swapped for another kind. The redeem
request carries the chosen kind only for a reading that lists kinds. ChatGPT
has no kind breakdown and keeps its existing request.
For either provider, **Options…** appears at 90% usage when an account-bound
banked reset is available. An active automatic choice or pending request keeps
its management controls available. The options separate **Use now** from
one-shot automatic use; unavailable choices stay visible with an explanation.
Opening the options does not spend a reset or authorize automatic use.

For ChatGPT, **Use now** requires at least 90% weekly usage and an available
banked reset; the server applies the same floor. This is Headroom's conservative
near-the-limit policy, not the OpenAI API minimum. [OpenAI's published rules](https://help.openai.com/en/articles/20001498-how-resets-work-in-codex)
allow manual use when a covered allowance has less than 80% remaining, and
assistant use at 10% remaining or less. A reset counts only when it restores a
qualifying allowance. The provider can still refuse a request; Headroom does not retry.

The automatic choice asks the server to hold one reset authorization for the
current account and weekly window. It is offered independently of immediate-use
permission, with fresh account-bound credits and a known future weekly reset
deadline. The server evaluates it after each completed ChatGPT poll and spends
at most once at 100% weekly usage; the desktop does not poll separately while an
authorization is armed. The authorization lives on the server, so it stays set
until it is used, canceled, or the weekly window ends, even if Headroom is closed
or the server restarts. **Auto…** reopens the dialog to use it now or
cancel. The server cancels it when the weekly window ends, the account changes,
credits run out, the reading stops qualifying, or a request is already pending;
a manual use also cancels it. A server without `reset_automation` support shows
"Update the server to use automatic resets." and cannot arm. Both choices use
the selected backend transport. Each confirmed request is submitted once,
without retries. Both spending choices stay disabled after submission,
including after a connection failure or app restart, until usage for the same
account falls below 90%; readings at 90–94.99% do not release the pending request.
The options explain that pending state without offering another spend.
Headroom schedules read-only usage refreshes after submission to pick up the
reset's effect. A later rise to 90% can permit another explicit choice when a
banked reset is available. Update both the desktop and server for these rules.

Claude uses the same confirmation and selected Local, HTTP(S), or SSH transport.
Its **Options…** button appears with an account-bound banked reset when Anthropic
reports that it can be used now, or when session or weekly usage reaches 90%.
**Use now** requires Anthropic's explicit `usable_now: true` for the chosen kind;
an unknown or false value blocks immediate use with an explanation, but does not
block planning automatic use. **Use automatically at limit** asks the server to
hold one reset authorization for the chosen kinds. A kind applies to a meter when
the meter is named by the kind's refills, or when the meter is weekly and the kind
returns usage to the weekly limit. With **Any matching reset**, every listed kind
with a positive count is authorized and the first applicable one is used at
whichever limit is reached; choosing one kind limits the authorization to it.
Automatic use requires a known future weekly reset deadline. The server
revalidates the account, credits, applicability, and weekly window after each
completed Claude poll, pauses while readings are unavailable, and cancels for an
ended or changed window, an account change, a lost kind or meter, exhausted
credits, or an existing request. Provider errors pause evaluation, with
cancellation still available. Unlike ChatGPT, Claude does not cancel merely
because usage falls below a floor. Each provider can hold its own server
authorization; the desktop's confirmation and submission slot is still
single-provider, and a manual use cancels the stored authorization. Spending a
reset cannot be undone. A durable Claude receipt prevents
another request until the server reports durably reconciled evidence for that
exact request UUID and account. The server compares a fresh bank status GET
against its final pre-submission balance, persists the resolution, and exposes
`reconciled_request_ids` through normal usage reads. Desktop count changes and
ordinary usage timestamps cannot release the receipt. Update both desktop and
server; older servers without that evidence leave pending receipts protected.
An `unavailable` result
means Anthropic declined the reset and no reset was used; it retains the same
receipt protection as other non-consuming terminal results until usage updates.
Old receipts without a provider remain ChatGPT receipts. Reset submission and
automatic firing are deliberately excluded from executable verification; the
reset-prohibited suite stays disabled and skip-only.

Headroom supports both remote connections and an owned local usage server on
Windows, macOS, and Linux. Windows can forward supported Cursor and Grok browser cookies
from Chrome, Edge, Brave, and Firefox through the bundled helper, but only to
the verified bundled server session, a configured HTTPS server, or the SSH
receiver. The helper
uses the current Windows user's browser encryption context; it cannot read other
users' profiles or bypass unsupported newer encrypted values, and macOS and Linux have no
browser helper. Official per-user packages
share the verified update flow described above. The WSL service remains a
separately managed deployment documented in
[the server deployment notes](../../server/deploy/wsl/README.md).

## Appearance and provider names

The interface uses the [Dracula palette](https://draculatheme.com/contribute),
with purple usage bars shared by every provider, white pacing markers, cyan under-pace text,
yellow, orange, and red concern levels based on the remaining allowance and time. Backgrounds, controls, settings, app icon, and tray
use the same palette. Muted text and surface shades are adapted for readability.

The server's `Codex` provider is displayed as **ChatGPT** throughout Headroom.
Its API identifier and saved ordering key remain `Codex`, preserving existing
connections, pacing calculations, and provider preferences. The server's
`OpenCodeGo` provider is displayed as **OpenCode Go**; its API identifier and
saved ordering key remain `OpenCodeGo`. `MuseCode` is displayed as
**Muse Code** in the same way. Antigravity keeps its name and appears only after
it is [enabled on the server](../../server/README.md#muse-code-and-antigravity).
Muse (muse.ai, a different product from Muse Code) also keeps its name and
appears only after it is [enabled on the server](../../server/README.md#muse);
read the terms note there first.

## Period divisions and parity

Meter notches represent hours in five-hour windows, days in weekly windows,
and seven-day boundaries in monthly windows. Monthly meters leave a shorter
final segment after day 28 when needed. Hover a notch to see its boundary.
The notches and pacing marker use the same period calculation, preferring a
validated reported start/end. Legacy Cursor monthly meters use a 30-day billing
estimate; legacy Grok and OpenCode Go monthly meters use a calendar-month
estimate. Weekly allowances retain weekly divisions independently of monetary
ledger periods. Unknown periods have no time notches.

See the [desktop parity audit](../../docs/desktop-parity.md) for restored features,
remaining omissions, and intentional differences.

## Pacing-aware warning colors

The original Windows UI switches between two fixed utilization threshold sets
depending on whether usage is above or below the expected pace. Headroom instead
measures how much of the allowance for the **remaining** window has already been
spent ahead of schedule:

```text
pressure = max(0, (used_percent - elapsed_percent) / (100 - elapsed_percent))
```

Pressure below 10% stays neutral purple; 10% is yellow, 25% orange, and 50% red.
These are presentation thresholds, not limits imposed by a provider. A tiny
positive pacing difference keeps neutral text and does not add a provider to
the attention count. Tooltips show the remaining allowance, time, and calculation.

| Used | Window elapsed | Remaining allowance spent early | Color |
| --- | --- | --- | --- |
| 12% | 10% | 2.2% | Purple |
| 82% | 80% | 10% | Yellow |
| 95% | 90% | 50% | Red |
| 90% | 90% | 0% | Purple |

A separate low-capacity floor applies even on/under pace: 95% used is at least
yellow, 99% at least orange, and 100% red. Without a usable reset window, the
original percentage fallback applies: yellow at 50%, orange at 75%, red at 90%.
Expired or unrecognized windows do not produce an invented pacing estimate.

The dashboard, bar fills, percentages, pacing text, attention count, and primary
tray meter use the same state machine and update as time passes. This
compares against even spending across a window; it does not infer a recent burn
rate or predict future activity.

### Shared state machine

`warning.cpp` defines one tier table: thresholds, colors, labels, and whether an
upward transition alerts. The controller owns one state per provider/bucket and
reset window. QML and the tray read that state; they do not decide severity
independently. The meter's normal 30-second clock also permits recovery as time
passes without additional spending.

| Tier | Enter at pacing pressure | Recover below | Color | Pop-up on upward entry |
| --- | --- | --- | --- | --- |
| Normal | Below Watch | — | Purple | No |
| Watch | 10% | 8% | Yellow | No |
| Warning | 25% | 20% | Orange | Yes |
| Critical | 50% | 40% | Red | Yes |

Low-capacity guards also have hysteresis: Watch enters at 95% usage and releases
below 94%; Warning at 99% / below 98%; Critical at 100% / below 99.5%. With no
pacing, fallback tiers enter at 50/75/90% and release below 45/70/85%. A tier
recovers only when neither its pacing condition nor its capacity guard holds.
Escalation can jump directly to any tier; recovery can skip tiers as well.

Initial connection and each new reset window establish a baseline without
notification bursts. Later upward transitions into Warning or Critical notify
when enabled. Unchanged polls, downward transitions, and toggling notifications
back on do not notify. A genuine recovery followed by escalation
can alert again. Provider order changes do not reset state or re-arm alerts.

Connection failures freeze state. Expired known windows retain their state until
a replacement window arrives, avoiding false percentage-only alerts from old
readings at reset time. Provider failures retain prior bucket state until valid
data returns; removed buckets/providers are discarded. States are session-local;
restarting the app establishes a new baseline.
