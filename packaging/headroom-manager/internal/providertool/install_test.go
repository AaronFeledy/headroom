package providertool_test

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"testing"

	"github.com/AaronFeledy/claude-usage-widget/packaging/headroom-manager/contract"
	"github.com/AaronFeledy/claude-usage-widget/packaging/headroom-manager/internal/providertool"
	"github.com/AaronFeledy/claude-usage-widget/server/providercli"
)

func TestInstallPublishesAPrivateCopy(t *testing.T) {
	e := newEnv(t, linuxAMD64)
	r := e.release("1.5.26", []byte("synthetic agy 1\n"))
	e.publish(r)
	var phases []string
	installer := e.installer(providertool.Hooks{})
	installer.Progress = func(event providertool.Event) {
		if len(phases) == 0 || phases[len(phases)-1] != event.Phase {
			phases = append(phases, event.Phase)
		}
	}
	result, err := installer.Install(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	found, err := e.search.Locate()
	if err != nil {
		t.Fatal(err)
	}
	dir := e.dir()
	if found.Origin != "managed" || found.Version != "1.5.26" || found.Dir != dir || found.Path != result.Path {
		t.Fatalf("Locate = %+v, result %+v", found, result)
	}
	if result.Outcome != "installed" || result.Version != "1.5.26" || result.Previous != "" || result.Dir != dir || !result.Durable {
		t.Fatalf("result = %+v", result)
	}
	if data, _ := os.ReadFile(found.Path); !bytes.Equal(data, r.payload) {
		t.Fatalf("executable = %q", data)
	}
	if want := []string{"checking", "downloading", "unpacking", "finishing"}; !slices.Equal(phases, want) {
		t.Fatalf("phases = %v, want %v", phases, want)
	}
	if runtime.GOOS == "windows" {
		return
	}
	slot := filepath.Dir(found.Path)
	toolDir := filepath.Dir(dir)
	modes := map[string]os.FileMode{
		filepath.Dir(toolDir): 0o700, toolDir: 0o700, dir: 0o700, filepath.Join(dir, "versions"): 0o700,
		slot: 0o500, found.Path: 0o500, filepath.Join(slot, providercli.RecordFile): 0o400,
		filepath.Join(dir, providercli.PointerFile): 0o600, filepath.Join(dir, providercli.LockFile): 0o600,
	}
	for name, want := range modes {
		info, err := os.Lstat(name)
		if err != nil || info.Mode().Perm() != want {
			t.Errorf("%s mode = %v %v, want %v", name, info.Mode().Perm(), err, want)
		}
	}
}

func TestInstallWindowsArtifactBecomesAgyExe(t *testing.T) {
	e := newEnv(t, windowsAMD64)
	r := e.release("1.5.26", []byte("MZ synthetic agy\n"))
	e.publish(r)
	result, err := e.installer(providertool.Hooks{}).Install(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	found, err := e.search.Locate()
	if err != nil || filepath.Base(found.Path) != "agy.exe" || found.Path != result.Path || found.Version != "1.5.26" {
		t.Fatalf("Locate = %+v %v", found, err)
	}
	if data, _ := os.ReadFile(found.Path); !bytes.Equal(data, r.payload) {
		t.Fatalf("agy.exe = %q", data)
	}
}

func TestSameManifestTwiceIsCurrent(t *testing.T) {
	e := newEnv(t, linuxAMD64)
	r := e.release("1.5.26", []byte("synthetic agy\n"))
	e.publish(r)
	if _, err := e.installer(providertool.Hooks{}).Install(context.Background()); err != nil {
		t.Fatal(err)
	}
	result, err := e.installer(providertool.Hooks{}).Install(context.Background())
	if err != nil || result.Outcome != "current" || result.Version != "1.5.26" || !result.Durable {
		t.Fatalf("second install = %+v %v", result, err)
	}
	if e.transport.count(e.manifestURL()) != 2 || e.transport.count(r.url) != 1 {
		t.Fatalf("manifest requests %d, downloads %d", e.transport.count(e.manifestURL()), e.transport.count(r.url))
	}
}

func TestNewManifestUpdatesAndPrunes(t *testing.T) {
	e := newEnv(t, linuxAMD64)
	e.publish(e.release("1.5.26", []byte("old agy\n")))
	if _, err := e.installer(providertool.Hooks{}).Install(context.Background()); err != nil {
		t.Fatal(err)
	}
	e.publish(e.release("1.5.27", []byte("new agy\n")))
	result, err := e.installer(providertool.Hooks{}).Install(context.Background())
	if err != nil || result.Outcome != "updated" || result.Previous != "1.5.26" || result.Version != "1.5.27" {
		t.Fatalf("update = %+v %v", result, err)
	}
	dir := e.dir()
	if names := slots(t, dir); len(names) != 1 || names[0] != activeSlot(t, dir) {
		t.Fatalf("versions = %v, active %s", names, activeSlot(t, dir))
	}
	if found, err := e.search.Locate(); err != nil || found.Version != "1.5.27" {
		t.Fatalf("Locate = %+v %v", found, err)
	}
}

func TestRepairIsAtomic(t *testing.T) {
	skipOnWindows(t)
	for _, failing := range []bool{false, true} {
		e := newEnv(t, linuxAMD64)
		r := e.release("1.5.26", []byte("agy release\n"))
		e.publish(r)
		if _, err := e.installer(providertool.Hooks{}).Install(context.Background()); err != nil {
			t.Fatal(err)
		}
		dir := e.dir()
		old, _ := e.search.Locate()
		resize(t, old.Path)
		if resized, err := e.search.Locate(); err != nil || resized.Version != "" {
			t.Fatalf("resized copy = %+v %v", resized, err)
		}
		pointerNamesASlot := func() {
			if _, err := os.Lstat(filepath.Join(dir, "versions", activeSlot(t, dir))); err != nil {
				t.Errorf("active.json names a missing slot: %v", err)
			}
		}
		hooks := providertool.Hooks{AfterSwitch: pointerNamesASlot, BeforeSwitch: func() error {
			pointerNamesASlot()
			if failing {
				return errors.New("before-switch failure")
			}
			return nil
		}}
		result, err := e.installer(hooks).Install(context.Background())
		if e.transport.count(r.url) != 2 {
			t.Fatalf("repair downloads = %d", e.transport.count(r.url))
		}
		found, locateErr := e.search.Locate()
		if failing {
			if err == nil || locateErr != nil || found.Path != old.Path || found.Version != "" {
				t.Fatalf("failed repair = %v; Locate %+v %v", err, found, locateErr)
			}
		} else if err != nil || locateErr != nil || found.Path == old.Path || found.Version != "1.5.26" || result.Version != "1.5.26" {
			t.Fatalf("repair = %+v %v; Locate %+v %v", result, err, found, locateErr)
		}
		if names := slots(t, dir); len(names) != 1 || names[0] != activeSlot(t, dir) {
			t.Fatalf("versions after repair (failing %v) = %v", failing, names)
		}
	}
}

func TestDurabilityFollowsTheDirectorySync(t *testing.T) {
	e := newEnv(t, linuxAMD64)
	e.publish(e.release("1.5.26", []byte("old agy\n")))
	if _, err := e.installer(providertool.Hooks{}).Install(context.Background()); err != nil {
		t.Fatal(err)
	}
	dir := e.dir()
	before, _ := e.search.Locate()
	pointerBefore, _ := os.ReadFile(filepath.Join(dir, providercli.PointerFile))
	failSync := func(failing string) func(string) error {
		return func(path string) error {
			if path == failing {
				return errors.New("sync failed")
			}
			return contract.SyncDirectory(path)
		}
	}

	e.publish(e.release("1.5.27", []byte("new agy\n")))
	_, err := e.installer(providertool.Hooks{SyncDirectory: failSync(filepath.Join(dir, "versions"))}).Install(context.Background())
	pointerAfter, _ := os.ReadFile(filepath.Join(dir, providercli.PointerFile))
	if err == nil || !bytes.Equal(pointerAfter, pointerBefore) {
		t.Fatalf("install with versions unsynced = %v; pointer %s", err, pointerAfter)
	}
	if found, err := e.search.Locate(); err != nil || found != before || len(slots(t, dir)) != 1 {
		t.Fatalf("after failed sync Locate = %+v %v, versions %v", found, err, slots(t, dir))
	}

	result, err := e.installer(providertool.Hooks{SyncDirectory: failSync(dir)}).Install(context.Background())
	if err != nil || result.Durable || result.Outcome != "updated" {
		t.Fatalf("install with pointer unsynced = %+v %v", result, err)
	}
	if found, err := e.search.Locate(); err != nil || found.Version != "1.5.27" {
		t.Fatalf("Locate = %+v %v", found, err)
	}
	if names := slots(t, dir); len(names) != 2 {
		t.Fatalf("versions after an unconfirmed switch = %v, want both slots", names)
	}
	// A subsequent run once the directory sync succeeds confirms durability and prunes the old slot.
	confirmed, err := e.installer(providertool.Hooks{}).Install(context.Background())
	if err != nil || !confirmed.Durable || confirmed.Outcome != providertool.OutcomeCurrent {
		t.Fatalf("follow-up install = %+v %v, want durable current", confirmed, err)
	}
	if names := slots(t, dir); len(names) != 1 {
		t.Fatalf("versions after confirmed current install = %v, want 1 pruned slot", names)
	}
}

func TestNoSpaceStopsBeforeDownloading(t *testing.T) {
	e := newEnv(t, linuxAMD64)
	r := e.release("1.5.26", []byte("agy\n"))
	e.publish(r)
	_, err := e.installer(providertool.Hooks{FreeSpace: func(string) (uint64, error) { return 1279 << 20, nil }}).Install(context.Background())
	if !errors.Is(err, providertool.ErrNoSpace) || providertool.Code(err) != "no_space" || e.transport.count(r.url) != 0 {
		t.Fatalf("install = %v, downloads %d", err, e.transport.count(r.url))
	}
}

// resize appends to a copy's read-only executable, as agy updating itself would.
func resize(t *testing.T, path string) {
	t.Helper()
	if err := os.Chmod(path, 0o700); err != nil {
		t.Fatal(err)
	}
	file, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = file.WriteString("grown\n"); err != nil {
		t.Fatal(err)
	}
	file.Close()
	if err = os.Chmod(path, 0o500); err != nil {
		t.Fatal(err)
	}
}
