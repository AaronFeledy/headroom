// Package musecode reads Muse Code plan usage by running the user's own muse
// CLI.
//
// # Why the CLI
//
// Meta's Model API Terms (section 3.2) restrict the Muse Code subscription
// credential to the coding harness. Headroom therefore never opens, decodes,
// refreshes, or sends the sign-in token and never calls Meta's HTTP APIs. Each
// poll runs `muse usage --json` with these fixed arguments and nothing else.
// muse.ai, Meta's consumer agent, is a different product and is not read.
//
// # Where Headroom looks
//
// The auth file is providers.musecode.credentials_path, then $MUSE_AUTH_PATH,
// then $XDG_CONFIG_HOME/muse/auth.json, then ~/.config/muse/auth.json (the same
// home-relative default on Windows). Only schema_version and
// providers.meta.{mechanism, storage, user_email} are decoded, into a struct
// with no token fields. A missing file is signed_out and starts no process. An
// api_key mechanism is signed_in with an error, because API keys carry no plan
// allowance, and starts no process. Only an oauth sign-in runs the CLI; any
// other mechanism is signed_out.
//
// The binary is $MUSE_INSTALL_DIR/muse, then ~/.local/bin/muse, then PATH; on
// Windows it is %LOCALAPPDATA%\Programs\muse\muse.cmd, then PATH. A missing
// binary is reported with the sign-in still signed_in.
//
// # Running the CLI
//
// The child inherits the server's environment without META_API_KEY, which
// would switch the CLI to API-key billing, plus MUSE_NO_AUTO_UPDATE=1,
// MUSE_LOGIN=0, MUSE_LAUNCHER_INSTALL=0, NO_COLOR=1, and MUSE_AUTH_PATH when a
// path is configured. clirun bounds the run to 30 seconds, kills the process
// tree on timeout, attaches no terminal, and caps the output. Stderr is matched
// only for "not logged in" and is never logged or returned.
//
// # Mapping
//
// Only schemaVersion 1 is accepted; unknown fields are ignored.
// allowance.window becomes session ("5-Hour") and allowance.weekly becomes
// weekly; usedPercent is already a percent, clamped to 0-100 but never scaled,
// and resetsAtMs is epoch milliseconds. A missing window means the 5-hour
// window is idle, so session is omitted rather than reported as 0%. The tier,
// bounded to 200 printable characters, is the subtitle. A null allowance maps
// reason api_key to the API-key error, no_allowance to "No Muse Code
// subscription allowance", and anything else to a failed reading, which keeps
// the last good meters as stale.
//
// Every failure is FailureOther, so the poller never retries within seconds
// and starts extra processes. The poll policy spaces runs five to thirty
// minutes apart, and a failed run whose process started still holds that
// spacing against manual refreshes. The credential epoch binds meters to the auth file path and
// the recorded email, both non-secret.
package musecode
