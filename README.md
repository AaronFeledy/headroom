# Headroom

**Know how much AI usage you have left, without checking eight dashboards.**

Headroom brings Claude, ChatGPT, Cursor, Grok, OpenCode Go, Muse Code,
Antigravity, and Muse usage into one tray app for Windows, macOS, and Linux. See
your remaining allowance, when limits reset, and whether you're on pace to run
out. Prefer the terminal? The same installation includes a live CLI dashboard.

[![Build](https://github.com/AaronFeledy/headroom/actions/workflows/build.yml/badge.svg)](https://github.com/AaronFeledy/headroom/actions/workflows/build.yml)
[![Release](https://img.shields.io/github/v/release/AaronFeledy/headroom)](https://github.com/AaronFeledy/headroom/releases/latest)
[![License](https://img.shields.io/github/license/AaronFeledy/headroom)](LICENSE)

<img src="docs/images/headroom-overview.png" width="744" alt="Headroom showing Claude, ChatGPT, Cursor, and Grok usage with reset countdowns and a system-tray meter">

## Why Headroom?

- **One place for your limits.** Track session, weekly, model, and credit meters
  as reported by each provider.
- **A glance instead of a dashboard visit.** Keep your preferred provider's usage
  in the tray; drag provider rows to change the order.
- **A warning before you run out.** See reset countdowns and estimated usage pace,
  with desktop alerts when usage enters Warning or Critical.
- **Desktop or terminal, local or remote.** Use your existing sign-ins on this
  computer, or monitor a server over SSH or HTTPS.

## Install

The installer selects the latest stable package for your OS and CPU, verifies
it, and installs it for your user. Desktop packages include the app, local usage
server, and CLI; no separate Qt or Go installation is needed.

### Windows

Run in PowerShell 5.1 or newer:

```powershell
irm https://raw.githubusercontent.com/AaronFeledy/headroom/main/install.ps1 | iex
```

### macOS and Linux

Requires `curl`, `tar`, and Python 3. On macOS, install Python 3 first if it isn't
available, using Apple Command Line Tools or your package manager.

```bash
curl -fsSL https://raw.githubusercontent.com/AaronFeledy/headroom/main/install.sh | sh
```

| Platform | Desktop support |
| --- | --- |
| Windows | x64: Windows 10 1809+; ARM64: Windows 11 |
| macOS | Apple Silicon and Intel, macOS 14.4+ |
| Linux | x86_64, Ubuntu 22.04-compatible desktop libraries; X11 and Wayland |

Linux ARM64 is supported by the [CLI-only package](#cli-only-installation).
macOS packages are ad-hoc signed, **not Developer ID signed or Apple-notarized**.
Use the installer rather than moving the internal app bundle out of a release archive.
See [releases](https://github.com/AaronFeledy/headroom/releases/latest) for
downloads and [packaging](packaging/README.md) for custom paths and Linux runtime
dependencies.

When you reinstall, a healthy running Headroom installation coordinates its own
restart. The installer confirms which generation is running and tells you if
startup needs attention. Settings and provider sign-ins are retained.

## Get started

1. **Open Headroom.** The installer launches the desktop app. Later, open it from
   the Windows Start menu, `~/Applications/Headroom.app` on macOS, or the Linux
   application menu. You can also run `headroom desktop`.
2. **Keep Local mode for this computer.** Headroom connects to a compatible local
   server or starts its bundled server automatically. No server setup is needed
   for the usual desktop installation.
3. **Check your sign-ins.** Headroom reads existing provider credentials on the
   computer running the server and shows a card for each provider it finds a
   sign-in for. Sign in to another supported provider and its card appears on
   its own. If a provider needs attention, follow its sign-in prompt; run any
   suggested command yourself on that computer.

| Provider | Where Headroom looks for a sign-in |
| --- | --- |
| Claude | Claude Code credentials (macOS Keychain first), with an OpenCode fallback |
| ChatGPT | Codex CLI credentials, with an OpenCode fallback |
| Cursor | cursor-agent, the Cursor app, or supported browser sign-ins |
| Grok | Grok CLI credentials, with a browser sign-in fallback |
| OpenCode Go | OpenCode CLI API key or console sign-in |
| Muse Code | Muse Code CLI browser sign-in; Headroom runs your own `muse usage --json` |
| Antigravity | Off by default; when enabled, Headroom runs your `agy` CLI, or a private copy it can install |
| Muse | Off by default; when enabled, your muse.ai browser sign-in |

Headroom never reads the Muse Code or Antigravity sign-in token. It asks each
CLI for its usage instead. Antigravity stays off until you turn it on, because
Headroom then starts `agy` every five to thirty minutes; see
[what that involves](server/README.md#muse-code-and-antigravity). If you have
`agy`, Headroom runs yours. If you don't, it can download Google's release into
its own folder, without adding it to your `PATH`; see
[the Antigravity CLI](docs/cli.md#the-antigravity-cli) for installing, signing
in, updating, and removing it. Turn providers on or off in the desktop's
[**Settings > Providers**](clients/desktop/README.md#providers-in-settings), or
with [`headroom providers`](docs/cli.md#providers) on the server's computer.

Muse is [muse.ai](https://muse.ai), Meta's personal agent, and a different
product from Muse Code. muse.ai has no usage API, so Headroom reads the same
figures its Settings dialog shows, using your browser sign-in. muse.ai's terms
and `robots.txt` restrict automated access, and a site update can break the
reading. It stays off until you turn it on in the same places; read the
[terms note](server/README.md#muse) first.

Windows desktop packages can share supported Cursor, Grok, and Muse browser
sign-ins with the server. Control this with **Share browser sign-ins with the server** in
Settings. The [provider guide](server/README.md#configuration) covers credential
locations, WSL discovery, and disabling providers you don't use. In server
configuration and the API, ChatGPT is named `Codex`, OpenCode Go is named
`OpenCodeGo`, and Muse Code is named `MuseCode`.

Click the tray icon to see your meters. Drag your main provider to the top to use
it for the tray meter, or set **Tray icon** to **Nearest limit** in Settings
to follow whichever provider is nearest its limit. In Settings, set **Usage
meters** to **Remaining** to see how much is left. You can also right-click
a meter or its percentage to change this choice. Enable **Start Headroom when
I sign in** in Settings if you'd like it available at login. Usage pace is an estimate; the
[desktop guide](clients/desktop/README.md) explains the indicators and alerts.

### Multiple Claude accounts

To watch more than one Claude subscription, add each extra account on the
computer that runs the server:

```sh
headroom accounts add claude work --label Work
```

The command signs the account in to Claude Code with its own config directory,
adds it to the server config, and restarts the server Headroom started (the
desktop app's bundled server or your user's `headroom.service`). Each account
gets a `Claude (Work)` card that you can reorder or pin like any other.
`headroom accounts login claude work` signs it in again later. See
[multiple Claude accounts](server/README.md#multiple-claude-accounts) for
listing, renaming, disabling, removing, and the config format. Banked resets can
be used only from the default Claude account.

## Use it in the terminal

With the desktop open or a server already running:

```sh
headroom                 # live dashboard in a terminal
headroom --once          # one snapshot
headroom --json          # one snapshot as JSON
```

With no explicit address, the CLI uses the running desktop's selected connection
and provider order. If no desktop is running, it tries `127.0.0.1:7823`.
**Displaying usage does not start a server.** Piped output prints once by default.
The live terminal dashboard can send one look at startup to request a Muse
reading. Piped output, `TERM=dumb`, `--once`, `--plain`, and JSON output never do.

On Windows, open a new terminal after installation to pick up the CLI on PATH.
On Linux and macOS, ensure `~/.local/bin` is on your PATH.

### CLI-only installation

For a terminal, WSL, or a server without a desktop, install the CLI-only package.
It includes the usage server without Qt, and supports Windows
x64/ARM64, Linux x86_64/ARM64, and macOS 13+ on Intel and Apple Silicon.

```sh
curl -fsSL https://raw.githubusercontent.com/AaronFeledy/headroom/main/install.sh | sh -s -- --cli
```

On Windows, download [install.ps1](install.ps1), then run `./install.ps1 -CLI`
in PowerShell.

CLI-only installation does not start a server. To monitor this computer, run:

```sh
headroom serve
```

Leave it running, then use `headroom` in another terminal. The server reads your
existing provider sign-ins and listens on `127.0.0.1:7823` by default. For automatic
startup, see the [Linux/WSL service setup](docs/cli.md#linux-and-wsl-automatic-server-startup).
The [CLI guide](docs/cli.md) covers filtering, scripting, and connection options.

## Connect to another computer

Run the usage server where your provider credentials live, then choose its
connection in desktop Settings. **SSH is recommended for Linux and WSL servers**;
it uses your OpenSSH keys and trusted hosts. Follow the [SSH setup guide](docs/ssh.md).
Direct HTTP(S) connections are also available; use HTTPS for remote access.

The server requires an access token before listening beyond localhost. Saved
direct-connection tokens are stored in the desktop settings file, so treat it as
sensitive. Browser sign-ins are shared only with a verified bundled local server,
an HTTPS server with a verified certificate, or an SSH connection. See the
[server guide](server/README.md) for configuration and deployment details.

## Help

- **A provider asks for sign-in:** sign in on the server's computer, as the user
  running it. For a WSL server, run the suggested command inside WSL.
- **Claude says its sign-in expired on macOS:** Headroom reads Claude Code's
  Keychain sign-in but leaves refreshing it to Claude Code. Use Claude Code once,
  or run `claude auth login`.
- **A card says Headroom can't save a refreshed sign-in:** the server can read
  that sign-in but not write it back, for example through a read-only Docker
  mount, or from Windows into WSL. Use the tool named on the card once, or give
  the server [its own sign-in](server/README.md#credential-refresh).
- **No usage in the terminal:** open the desktop or start `headroom serve`, then
  check the provider sign-in status.
- **The desktop can't connect:** check Settings and diagnostics. An official
  installation can offer **Repair installation** for a missing bundled component.
- **Need to report a problem?** [Open an issue](https://github.com/AaronFeledy/headroom/issues)
  with your OS, Headroom version, and redacted diagnostics. Never include tokens,
  provider credentials, or browser cookies.
- **Found a security vulnerability?** Report it privately as described in the
  [security policy](SECURITY.md), not in a public issue.

## Documentation

| Guide | What's inside |
| --- | --- |
| [Desktop](clients/desktop/README.md) | Settings, shortcuts, notifications, troubleshooting, and source builds |
| [CLI](docs/cli.md) | Terminal options, services, source builds, and Windows/WSL pairing |
| [Server](server/README.md) | Provider configuration, API, Docker, and deployment |
| [SSH](docs/ssh.md) | Remote server setup and authentication |
| [Home Assistant](docs/home-assistant.md) | REST sensors; no add-on required or supplied |
| [Stream Deck](clients/streamdeck/README.md) | Build and install the optional plugin from source |
| [Packaging](packaging/README.md) | Install locations and runtime dependencies |

Building or contributing? Start with the component guides above and the
[repository guidelines](AGENTS.md) for the verification matrix.

## License

[MIT](LICENSE)
