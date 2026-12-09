// Package providercli finds a provider's command-line tool, including a private
// copy Headroom keeps for the user, without changing anything on disk.
//
// The server and the manager's installer both import it, so it holds only what
// the two sides must agree on: the tool descriptor (Lookup), the platform keys
// (PlatformFor), the folder rules (DataRoot, Search.Dir), the on-disk names and
// record types, the ancestor trust rule (CheckAncestors), the read-only lookup
// (Search.Locate, Search.Status), and the sign-in command for a copy outside a
// managed install (SignInCommand). Antigravity's agy is the only tool.
//
// # Read-only by construction
//
// This package creates, writes, locks, downloads, and starts nothing. It must
// not import net/http or name any download host or manifest URL; the
// manager's internal/providertool owns the download, extraction, lock, publish,
// and removal. It uses os/exec only for LookPath. Keep it that way: the server
// binary cannot download a tool because no server code can.
//
// # Where a copy lives
//
// The copy lives in <root>/tools/<id>/<platform key>. <root> is the first of
// an absolute HEADROOM_INSTALL_ROOT; on Windows %LOCALAPPDATA%\Headroom; on
// macOS $HOME/Library/Application Support/Headroom; elsewhere
// $XDG_DATA_HOME/headroom when XDG_DATA_HOME is absolute, else
// $HOME/.local/share/headroom. Relative values are ignored, because the server
// and the CLI would resolve them against different working directories. Inside
// the platform folder, active.json names a slot under versions/; the slot
// holds the executable and .install-complete.json. Both JSON files are read
// with an 8 KiB cap. A slot is never rewritten once active.json names it.
//
// # Resolution order
//
// Locate tries the tool's fixed locations, then PATH, then Headroom's copy. A
// hit that resolves inside <root>/tools/<id> is Headroom's, not the user's, and
// is skipped there. A user's own binary always wins over the copy.
//
// # Trust rules
//
// A copy is used only where no other, untrusted user could replace a path
// component. These rules must not be weakened, for example for group-writable
// folders, and the reader never repairs anything: a copy that fails is
// invisible.
//
// Rule A (CheckAncestors) covers every existing directory from the one under
// the filesystem root (on Windows, from the volume root) down to <root>. On
// Unix each must be a real directory owned by root or the current user, with no
// group or other write bit unless it is a root-owned sticky directory. This
// mirrors the SSH socket's rule in internal/sshaccess. On Windows each must not
// be a reparse point, must be owned by the current user, SYSTEM,
// Administrators, or TrustedInstaller, and must have a DACL in which no
// access-allowed entry for another account, applying to the directory itself,
// grants DELETE, FILE_DELETE_CHILD, WRITE_DAC, WRITE_OWNER, or GENERIC_ALL.
// Deny entries are ignored; any other entry type is refused.
//
// Rule B, the reader's form, covers tools/ down to the executable: real
// directories and regular files owned by the current user. On Unix none may
// have a group or other write bit (read bits are tolerated) and the executable
// needs its owner's execute bit. On Windows rule A's DACL test applies with
// FILE_WRITE_DATA, FILE_APPEND_DATA, and GENERIC_WRITE added, and no reparse
// points. The slot name must pass ValidSlot, the record's release_id must be
// the slot's first 32 characters, and the record must name this platform's
// executable. A size that differs from the record keeps the copy usable but
// reports its version as unknown, because agy may update itself in place.
//
// On macOS both rules look only at owners and mode bits; extended ACLs
// (chmod +a) are not examined, so a folder whose ACL lets another account
// modify or delete its entries is not detected. Only the folder's owner or
// root can add such an entry, and the manager's private-storage check has the
// same limit.
//
// If the slot active.json names, its record, or its executable has gone when
// Locate reads it, Locate reads active.json once more, so an install that
// replaced and pruned the copy meanwhile is still found.
package providercli
