// Package providertool installs and removes the private copy of a provider's
// command-line tool that server/providercli reads. Antigravity's agy is the
// only tool.
//
// # What it does, and what it never does
//
// Install fetches Google's manifest for this platform from one fixed URL, checks
// that the release URL is exactly the one the manifest's version and this
// platform name, downloads it with a hard size and time cap while computing its
// sha512, unpacks the single executable in process, and publishes it into a new
// slot under <root>/tools/<id>/<platform key>. Neither request follows a
// redirect or sends a credential or cookie; proxies come from the environment.
// Error text is authored here and never includes a response body, a header, or
// a proxy URL.
//
// Nothing here executes the download, starts any process, or writes outside
// <root>/tools. No path from a flag or a server is ever a write target.
//
// # Order of operations
//
//  1. Preflight, which only reads: no link at the platform folder or above
//     (contract.ValidateInstallRoot), rule A on <root>
//     (providercli.CheckAncestors), and the manager's private-storage rule on
//     every existing folder from tools down and on install.lock.
//  2. Create what is missing, top down. Folders above tools only have to pass
//     rule A after each is made; from tools down each folder is created with
//     its private protection already in place (contract.MkdirPrivate, which on
//     Windows passes the owner-only DACL to CreateDirectory), and one that
//     appears meanwhile is only validated, never re-protected.
//  3. Take install.lock without waiting. It is never unlinked.
//  4. Under the lock: fetch, download, unpack, sync, rename the staging folder to
//     a new slot, sync versions/, switch active.json atomically, sync the
//     platform folder, then prune every other slot.
//
// A failure or cancellation before active.json is replaced removes the new slot
// and staging and is an error; the previous copy stays exactly as it was. Once
// active.json is replaced the result is success. If the platform folder cannot
// then be synced the result is not Durable and no slot is pruned, so a crash
// that brings back the old pointer still finds its slot.
//
// Remove deletes active.json first, then every slot and staging folder, and
// leaves the folders and install.lock in place.
package providertool
