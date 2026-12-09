package providertool

import (
	"context"
	"net/http"
	"os"
	"path/filepath"
	"runtime"

	"github.com/AaronFeledy/claude-usage-widget/packaging/headroom-manager/contract"
	"github.com/AaronFeledy/claude-usage-widget/server/providercli"
)

// Event phases, in the order Install reports them.
const (
	PhaseChecking    = "checking"
	PhaseDownloading = "downloading"
	PhaseUnpacking   = "unpacking"
	PhaseFinishing   = "finishing"
)

// Result outcomes.
const (
	OutcomeInstalled = "installed"
	OutcomeUpdated   = "updated"
	OutcomeCurrent   = "current"
)

const (
	defaultByteCap = 512 << 20
	// freeSpaceFloor is T3 Code's floor for the same download.
	freeSpaceFloor = 1280 << 20
)

// Installer installs or removes Headroom's copy of Search.Tool.
type Installer struct {
	Search    providercli.Search
	Transport http.RoundTripper // nil: the package's bounded transport
	Progress  func(Event)       // nil allowed; at most one call per 250 ms while downloading
	hooks     hooks
}

// hooks are test seams; zero values use the real behaviour.
type hooks struct {
	byteCap       int64
	freeSpace     func(string) (uint64, error)
	syncDirectory func(string) error
	syncFile      func(string) error
	beforeCreate  func()
	beforeSwitch  func() error
	afterSwitch   func()
	removeLocked  func()
}

// Event is one progress report. Total is -1 when unknown.
type Event struct {
	Phase, Version string
	Done, Total    int64
}

// Result is a completed Install. Durable is false when active.json was
// replaced but its folder could not be synced.
type Result struct {
	Outcome, Version, Previous, Path, Dir string
	Durable                               bool
}

// Install installs the current release, or updates or repairs the copy. It
// returns an error, a cancellation included, only when active.json was not
// replaced; once it is, the result is success.
func (i Installer) Install(ctx context.Context) (Result, error) {
	l, err := i.layout()
	if err != nil {
		return Result{}, err
	}
	found, err := l.preflight()
	if err != nil {
		return Result{}, err
	}
	if err = ctx.Err(); err != nil {
		return Result{}, err
	}
	if i.hooks.beforeCreate != nil {
		i.hooks.beforeCreate()
	}
	if err = l.create(found); err != nil {
		return Result{}, err
	}
	lock, err := l.acquire(found)
	if err != nil {
		return Result{}, err
	}
	defer lock.Close()
	result, err := i.installLocked(ctx, l)
	if err != nil && ctx.Err() != nil {
		return Result{}, ctx.Err()
	}
	return result, err
}

func (i Installer) installLocked(ctx context.Context, l layout) (Result, error) {
	i.report(Event{Phase: PhaseChecking, Total: -1})
	l.removeStale()
	r, err := fetchManifest(ctx, i.Transport, l.platform.Key, l.artifact)
	if err != nil {
		return Result{}, err
	}
	active, hasActive := l.readActive()
	previous := ""
	if hasActive && providercli.ValidVersion(active.record.Version) {
		previous = active.record.Version
	}
	if hasActive && l.holds(active, r) {
		// An earlier run may have switched the pointer without confirming it
		// or left an old slot behind while agy was running.
		durable := i.syncDirectory(l.dir) == nil
		if durable {
			l.prune(active.slot)
		}
		return Result{Outcome: OutcomeCurrent, Version: r.version, Previous: previous,
			Path: filepath.Join(l.versions, active.slot, l.platform.Executable), Dir: l.dir, Durable: durable}, nil
	}
	if free, spaceErr := i.freeSpace(l.dir); spaceErr == nil && free < freeSpaceFloor {
		return Result{}, ErrNoSpace
	}
	slot, err := i.stage(ctx, l, r)
	if err != nil {
		return Result{}, err
	}
	durable, err := i.switchPointer(ctx, l, slot)
	if err != nil {
		removeTree(filepath.Join(l.versions, slot))
		return Result{}, err
	}
	if durable {
		l.prune(slot)
	}
	outcome := OutcomeInstalled
	if previous != "" && previous != r.version {
		outcome = OutcomeUpdated
	}
	return Result{Outcome: outcome, Version: r.version, Previous: previous,
		Path: filepath.Join(l.versions, slot, l.platform.Executable), Dir: l.dir, Durable: durable}, nil
}

func (i Installer) report(event Event) {
	if i.Progress != nil {
		i.Progress(event)
	}
}

func (i Installer) byteCap() int64 {
	if i.hooks.byteCap > 0 {
		return i.hooks.byteCap
	}
	return defaultByteCap
}

func (i Installer) freeSpace(path string) (uint64, error) {
	if i.hooks.freeSpace != nil {
		return i.hooks.freeSpace(path)
	}
	return diskFree(path)
}

// syncDirectory makes a folder's entries durable.
func (i Installer) syncDirectory(path string) error {
	if i.hooks.syncDirectory != nil {
		return i.hooks.syncDirectory(path)
	}
	return contract.SyncDirectory(path)
}

// syncFile makes a file's data and metadata durable. A file whose write bits
// were removed is opened read-only, which fsync accepts on Unix; Windows needs
// write access and never has its modes changed.
func (i Installer) syncFile(path string) error {
	if i.hooks.syncFile != nil {
		return i.hooks.syncFile(path)
	}
	flag := os.O_RDONLY
	if !hostModes() {
		flag = os.O_RDWR
	}
	file, err := os.OpenFile(path, flag, 0)
	if err != nil {
		return err
	}
	defer file.Close()
	return file.Sync()
}

// hostModes reports whether Unix modes protect the tree on this host; Windows
// uses the private DACL instead.
func hostModes() bool { return runtime.GOOS != "windows" }
