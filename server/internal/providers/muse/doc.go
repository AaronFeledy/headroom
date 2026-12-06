// Package muse reads weekly usage for muse.ai, Meta's consumer agent, through
// the user's own browser sign-in. Muse Code (package musecode) is a different
// product.
//
// # Opt-in
//
// The provider is disabled by default (providers.muse.enabled). muse.ai's
// Terms (effective 2026-11-17) forbid reverse engineering and bulk scraping,
// and https://muse.ai/robots.txt prohibits collecting data through automated
// means without express written permission. A user who enables it reads only
// their own account, with scheduled polls at least five minutes apart.
//
// # Credential
//
// Headroom reads and sends only the hatch_sess cookie stored for host muse.ai
// or .muse.ai; other muse.ai cookies are never read or sent. Candidates are,
// in order, Firefox profiles on the server machine (only with
// browser_credentials, the default; Chromium profiles are detected and
// reported as encrypted, never decrypted), including Windows profiles seen
// from WSL, then a value a desktop pushed through
// PUT /api/v1/providers/muse/credentials, kept in memory only. Cookie
// databases are reread when one changes or every five minutes. Firefox
// discovery considers unexpired session cookies for path /, excluding
// partitioned and first-party-isolated cookies. Identical values are accepted;
// distinct values (including an empty value alongside a nonempty one) make
// the profile unreadable, and discovery moves on without sending either one.
// A value muse.ai refused is remembered by SHA-256 hash (at most 32) and skipped.
// The value is never logged, returned, or persisted; the credential epoch is
// a process-secret HMAC.
//
// # Protocol
//
// The usage reply comes from a Next.js server action whose ID changes with
// each site release. Discovery fetches https://muse.ai/ with the cookie and
// without following redirects, then the page's script chunks without any
// cookie: one names the settings module (`.A(<id>).then(({...Settings`),
// a loader row lists that module's chunks, and one of those holds the
// fetchSubscriptionAction ID (40 or more hex digits; the sibling
// fetchSubscriptionPlansAction is never used). Bounds: page and each chunk
// 4 MiB, at most 128 page chunks and 32 settings chunks fetched one at a
// time, 24 MiB per discovery, 20 seconds per request.
//
// The usage request is a POST to https://muse.ai/ with the cookie, the
// Next-Action ID, and same-origin Sec-Fetch headers (without them muse.ai
// answers 403), and body [{"includeAgreement":false}]. The text/x-component
// reply's subscription row maps percentUsed (already a percent, clamped to
// 0-100) and resetsAt (Unix seconds) to the weekly meter, the tier name to the
// subtitle, and a positive topupBalance (micro-dollars) to a status-only
// "Additional tokens" meter showing topupRowValueLabel or the dollar amount.
//
// The action ID is kept in memory only after a reply parses. A 400, 404, or
// 409 for a remembered ID causes one rediscovery and one retry; failing that,
// the reading reports that muse.ai changed.
//
// # Failures
//
// 401, 403, a redirect to https://auth.muse.ai/, or a page served as
// /oidc/logged-out refuse the cookie: the next candidate is tried within the
// same poll, and with none left the row is expired (a cookie existed) or
// signed_out. 429 is rate limited and 408 or 5xx transient. The poll policy
// spaces attempts five to thirty minutes apart, and any reply from muse.ai
// during a failed attempt holds that spacing.
package muse
