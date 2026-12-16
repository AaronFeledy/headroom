// Package antigravity reads Google Antigravity plan usage by running the
// agy CLI: the user's own, or else Headroom's private copy.
//
// # Why the CLI, and why opt-in
//
// Headroom never opens, decodes, refreshes, or sends Antigravity credentials
// and never calls Google's private APIs. Each poll runs
// `agy usage --json` with these fixed arguments only (CLI 1.5.22 or newer
// required). After usage succeeds, an optional, cached (10m fresh / 30m stale)
// `agy -p /credits --output-format json` read populates `usage_details.credits`
// without failing usage or altering authentication on errors. This checks quotas
// and credits without starting a conversation. Section 6
// of Google's Antigravity Terms explicitly permits running the unmodified
// CLI in headless mode, and Google's FAQ says
// the same, so enabling the provider needs no terms acknowledgement. It is
// still disabled by default and runs only after providers.antigravity.enabled
// is set, because it then starts agy every five to thirty minutes and Windows
// has no shim to stop a failed sign-in from opening a browser.
// credentials_path is ignored.
//
// # Running the CLI
//
// The binary comes from providercli.Search.Locate on every poll:
// ~/.local/bin/agy, /opt/homebrew/bin/agy, /usr/local/bin/agy, then PATH (on
// Windows %LOCALAPPDATA%\agy\bin\agy.exe, then PATH), then Headroom's private
// copy under <data root>/tools/antigravity/<platform>. A hit inside that folder
// is not the user's own, and a copy under a folder another user could change is
// ignored (see providercli). This package only reads the copy; the manager's
// `headroom providers install antigravity` downloads it. A missing binary is
// signed_out with no sign-in command and starts no process. The same run
// applies to either binary: the child inherits the server's
// environment plus AGY_CLI_DISABLE_AUTO_UPDATE=true (only the literal true
// works) and NO_COLOR=1. On Unix a private per-run directory with open and
// xdg-open shims that exit 1 is put first on PATH and named by BROWSER, then
// removed, so a failed silent sign-in cannot open a browser on every poll.
// Windows has no shim. clirun bounds the run to 90 seconds (a cold start can
// pass a minute), kills the process tree on timeout, attaches no terminal, and
// caps the output; the poll policy raises the poller's fetch bound to match.
//
// # Mapping
//
// The envelope's status must be SUCCESS and command.name usage. "authentication
// required" or "please sign in" in the reported error or stderr is signed_out;
// an unsupported usage subcommand asks the user to update the CLI. Every
// failure is FailureOther with a fixed message, and no CLI text is logged
// or returned.
//
// # Sign-in
//
// The sign-in command (and reauth command) appears only where usage.NewAuth
// emits one: none without agy; agy for the user's own; for Headroom's copy,
// Options.CopySignInCommand, which server/app sets to
// `headroom providers login antigravity` on a managed install (nonempty
// HEADROOM_INSTALL_ROOT in the server's environment), else
// providercli.SignInCommand's path form. While the copy is in use, a signed-out
// reply says "Not signed in to Antigravity. Run: <that command>" and a CLI too
// old for the usage subcommand says "Headroom's copy of agy is too old. Run:
// headroom providers install antigravity"; the user's own keeps "Run agy to
// sign in." and the update message.
// command.data.groups[].buckets[] with window "5h" map to the session family
// and "weekly" to the weekly family; other windows are ignored. The bucket id
// without its -5h or -weekly suffix names the meter: gemini is bare session or
// weekly, 3p is session_claude_gpt or weekly_claude_gpt, and anything else is
// session_<slug> or weekly_<slug> with [^a-z0-9]+ replaced by _. The label is
// "Gemini", "Claude and GPT", or another group's reported name, plus " 5-Hour"
// or " Weekly". Utilization is
// (1 - remaining_fraction) * 100, clamped; reset_time is RFC3339. The Unix
// epoch means the window has not started and maps to null. A disabled
// bucket or one without remaining_fraction is omitted, so free accounts show
// only their weekly meters.
//
// Every poll uses the five-to-thirty-minute policy, and no failure takes the
// transient retry path. A failed run whose process started still holds that
// spacing, so a manual refresh cannot start another at once. The credential
// epoch is the resolved binary path for the user's own agy, and the copy's
// platform folder for Headroom's copy, so updating the copy keeps last-good
// meters and reset times.
package antigravity
