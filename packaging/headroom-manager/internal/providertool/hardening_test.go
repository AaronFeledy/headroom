package providertool_test

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/AaronFeledy/claude-usage-widget/packaging/headroom-manager/contract"
	"github.com/AaronFeledy/claude-usage-widget/packaging/headroom-manager/internal/providertool"
	"github.com/AaronFeledy/claude-usage-widget/server/providercli"
)

func TestFolderMadeBeforeCreationIsCheckedAndUsed(t *testing.T) {
	platform := linuxAMD64
	if runtime.GOOS == "windows" {
		platform = windowsAMD64
	}
	for _, made := range []int{1, 4} {
		t.Run(fmt.Sprintf("%d folders", made), func(t *testing.T) {
			e := newEnv(t, platform)
			e.publish(e.release("1.5.26", []byte("agy\n")))
			dir, err := e.search.Dir()
			if err != nil {
				t.Fatal(err)
			}
			tools := filepath.Join(e.root, "tools")
			folders := []string{tools, filepath.Join(tools, "antigravity"), dir, filepath.Join(dir, providercli.VersionsDir)}
			// Another install makes them, privately, between this one's preflight and its create.
			hooks := providertool.Hooks{BeforeCreate: func() {
				if err := os.MkdirAll(e.root, 0o700); err != nil {
					t.Fatal(err)
				}
				for _, folder := range folders[:made] {
					if err := contract.MkdirPrivate(folder); err != nil {
						t.Fatal(err)
					}
				}
			}}
			result, err := e.installer(hooks).Install(context.Background())
			if err != nil || result.Outcome != providertool.OutcomeInstalled {
				t.Fatalf("Install = %+v, %v; want installed", result, err)
			}
			if found, err := e.search.Locate(); err != nil || found.Origin != "managed" || found.Version != "1.5.26" {
				t.Fatalf("Locate = %+v, %v", found, err)
			}
		})
	}
}

func TestFolderPlantedBeforeCreationIsRefused(t *testing.T) {
	skipOnWindows(t)
	for _, level := range []string{"above the root", "the root"} {
		for _, plant := range []string{"symlink", "mode 0777"} {
			t.Run(level+"/"+plant, func(t *testing.T) {
				e := newEnvAt(t, linuxAMD64, filepath.Join("mid", "headroom"))
				outside := outsideSentinel(t, e.home)
				e.publish(e.release("1.5.26", []byte("agy\n")))
				planted := filepath.Dir(e.root)
				if level == "the root" {
					mkdirs(t, planted)
					planted = e.root
				}
				before := snapshot(t, outside)
				hooks := providertool.Hooks{BeforeCreate: func() {
					var err error
					if plant == "symlink" {
						err = os.Symlink(outside, planted)
					} else if err = os.Mkdir(planted, 0o700); err == nil {
						err = os.Chmod(planted, 0o777)
					}
					if err != nil {
						t.Fatal(err)
					}
				}}
				_, err := e.installer(hooks).Install(context.Background())
				if !errors.Is(err, providertool.ErrUnsafeDirectory) || !strings.Contains(err.Error(), planted) {
					t.Fatalf("Install = %v, want ErrUnsafeDirectory naming %s", err, planted)
				}
				if e.transport.total() != 0 {
					t.Fatalf("requests = %d, want none", e.transport.total())
				}
				if after := snapshot(t, outside); after != before {
					t.Fatalf("outside changed:\n%s\n%s", before, after)
				}
				if plant == "mode 0777" {
					if entries, err := os.ReadDir(planted); err != nil || len(entries) != 0 {
						t.Fatalf("written beneath %s: %v %v", planted, entries, err)
					}
				}
			})
		}
	}
}

func TestCopyWithoutExecuteBitIsRepaired(t *testing.T) {
	skipOnWindows(t)
	e := newEnv(t, linuxAMD64)
	r := e.release("1.5.26", []byte("agy\n"))
	e.publish(r)
	first, err := e.installer(providertool.Hooks{}).Install(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if err = os.Chmod(first.Path, 0o400); err != nil {
		t.Fatal(err)
	}
	result, err := e.installer(providertool.Hooks{}).Install(context.Background())
	if err != nil || result.Outcome != "installed" || result.Path == first.Path || e.transport.count(r.url) != 2 {
		t.Fatalf("repair = %+v %v, downloads %d", result, err, e.transport.count(r.url))
	}
	if found, err := e.search.Locate(); err != nil || found.Path != result.Path {
		t.Fatalf("Locate = %+v %v", found, err)
	}
}

func TestFinalModesAreSyncedBeforeThePointerNamesTheSlot(t *testing.T) {
	skipOnWindows(t)
	e := newEnv(t, linuxAMD64)
	e.publish(e.release("1.5.26", []byte("agy\n")))
	dir := e.dir()
	synced := map[string]os.FileMode{}
	record := func(path string) {
		if info, err := os.Lstat(path); err == nil {
			synced[filepath.Base(path)] = info.Mode().Perm()
		}
	}
	slotSynced := false
	hooks := providertool.Hooks{
		SyncFile: func(path string) error {
			record(path)
			return nil
		},
		SyncDirectory: func(path string) error {
			if providercli.ValidSlot(filepath.Base(path)) {
				info, err := os.Lstat(path)
				_, pointerErr := os.Lstat(filepath.Join(dir, providercli.PointerFile))
				slotSynced = err == nil && info.Mode().Perm() == 0o500 && errors.Is(pointerErr, os.ErrNotExist)
			}
			return contract.SyncDirectory(path)
		},
	}
	if _, err := e.installer(hooks).Install(context.Background()); err != nil {
		t.Fatal(err)
	}
	if synced["antigravity"] != 0o500 || synced[providercli.RecordFile] != 0o400 || !slotSynced {
		t.Fatalf("modes at sync = %v, sealed slot synced before the switch %v", synced, slotSynced)
	}
}

func TestCurrentReportsAnUnconfirmedPointer(t *testing.T) {
	e := newEnv(t, linuxAMD64)
	e.publish(e.release("1.5.26", []byte("agy\n")))
	if _, err := e.installer(providertool.Hooks{}).Install(context.Background()); err != nil {
		t.Fatal(err)
	}
	dir := e.dir()
	failPlatformFolder := func(path string) error {
		if path == dir {
			return errors.New("sync failed")
		}
		return contract.SyncDirectory(path)
	}
	result, err := e.installer(providertool.Hooks{SyncDirectory: failPlatformFolder}).Install(context.Background())
	if err != nil || result.Outcome != "current" || result.Durable {
		t.Fatalf("current with an unconfirmed folder = %+v %v", result, err)
	}
}

func TestRemoveKeepsTheSlotsWhenThePointerRemovalIsUnconfirmed(t *testing.T) {
	e := newEnv(t, linuxAMD64)
	e.publish(e.release("1.5.26", []byte("agy\n")))
	if _, err := e.installer(providertool.Hooks{}).Install(context.Background()); err != nil {
		t.Fatal(err)
	}
	dir := e.dir()
	failPlatformFolder := func(path string) error {
		if path == dir {
			return errors.New("sync failed")
		}
		return contract.SyncDirectory(path)
	}
	removed, err := e.installer(providertool.Hooks{SyncDirectory: failPlatformFolder}).Remove(context.Background())
	if !removed || !errors.Is(err, providertool.ErrWrite) || !strings.Contains(err.Error(), "no longer used") {
		t.Fatalf("Remove = %v %v", removed, err)
	}
	if names := slots(t, dir); len(names) != 1 {
		t.Fatalf("versions = %v, want the slot kept", names)
	}
	if _, err = e.search.Locate(); !errors.Is(err, providercli.ErrNotFound) {
		t.Fatalf("Locate = %v", err)
	}
}

func TestArchiveMetadataPastTheBoundIsRefused(t *testing.T) {
	e := newEnv(t, linuxAMD64)
	r := e.release("1.5.26", []byte("agy\n"))
	r.body = paxPaddedArchive(t, r.payload, 8)
	r.sha512 = digest(r.body)
	e.publish(r)
	_, err := e.installer(providertool.Hooks{ByteCap: 1 << 20}).Install(context.Background())
	if !errors.Is(err, providertool.ErrArchive) {
		t.Fatalf("Install = %v, want ErrArchive", err)
	}
	assertNothingPublished(t, e)
}

func TestCancelDuringExtractionPublishesNothing(t *testing.T) {
	e := newEnv(t, linuxAMD64)
	e.publish(e.release("1.5.26", []byte("agy\n")))
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	installer := e.installer(providertool.Hooks{})
	installer.Progress = func(event providertool.Event) {
		if event.Phase == "unpacking" {
			cancel()
		}
	}
	_, err := installer.Install(ctx)
	if providertool.Code(err) != "cancelled" {
		t.Fatalf("Install = %v", err)
	}
	assertNothingPublished(t, e)
}
