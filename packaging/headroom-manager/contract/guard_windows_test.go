//go:build windows

package contract

import (
	"fmt"
	"path/filepath"
	"sync/atomic"
	"testing"
	"unsafe"

	"golang.org/x/sys/windows"
)

// setDACL replaces path's DACL with the one in sddl.
func setDACL(t *testing.T, path, sddl string) {
	t.Helper()
	descriptor, err := windows.SecurityDescriptorFromString(sddl)
	if err != nil {
		t.Fatal(err)
	}
	dacl, _, err := descriptor.DACL()
	if err != nil {
		t.Fatal(err)
	}
	if err = windows.SetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION|windows.PROTECTED_DACL_SECURITY_INFORMATION, nil, nil, dacl, nil); err != nil {
		t.Fatal(err)
	}
}

func TestMkdirPrivateWindowsInheritsNothing(t *testing.T) {
	owner, err := currentOwnerIdentity()
	if err != nil {
		t.Fatal(err)
	}
	parent := t.TempDir()
	// The owner keeps full control; Everyone gets an inheritable Modify entry.
	setDACL(t, parent, "D:P(A;OICI;FA;;;"+owner+")(A;OICI;0x1301bf;;;WD)")
	child := filepath.Join(parent, "private")
	if err = MkdirPrivate(child); err != nil {
		t.Fatal(err)
	}
	descriptor, err := windows.GetNamedSecurityInfo(child, windows.SE_FILE_OBJECT, windows.OWNER_SECURITY_INFORMATION|windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		t.Fatal(err)
	}
	control, _, err := descriptor.Control()
	if err != nil || control&windows.SE_DACL_PROTECTED == 0 {
		t.Fatalf("DACL is not protected: %v %v", control, err)
	}
	dacl, _, err := descriptor.DACL()
	if err != nil || dacl == nil || dacl.AceCount != 1 {
		t.Fatalf("DACL = %v %v, want one entry", dacl, err)
	}
	var ace *windows.ACCESS_ALLOWED_ACE
	if err = windows.GetAce(dacl, 0, &ace); err != nil {
		t.Fatal(err)
	}
	expected, _ := windows.StringToSid(owner)
	sid := (*windows.SID)(unsafe.Pointer(&ace.SidStart))
	if ace.Header.AceType != windows.ACCESS_ALLOWED_ACE_TYPE || ace.Header.AceFlags != 0 || ace.Mask != privateFileAllAccess || !sid.Equals(expected) {
		t.Fatalf("entry = type %d flags %#x mask %#x sid %s", ace.Header.AceType, ace.Header.AceFlags, ace.Mask, sid)
	}
}

// TestMkdirPrivateWindowsHasNoInheritedWindow watches each new directory from
// another goroutine while MkdirPrivate creates it. A directory created first
// and protected after carries the parent's inheritable Everyone entry for a
// moment, which the watcher can see; one created with its descriptor never
// does. The watcher can miss that moment, so a pass does not prove much on its
// own, but a correct MkdirPrivate can never fail it.
func TestMkdirPrivateWindowsHasNoInheritedWindow(t *testing.T) {
	owner, err := currentOwnerIdentity()
	if err != nil {
		t.Fatal(err)
	}
	everyone, err := windows.CreateWellKnownSid(windows.WinWorldSid)
	if err != nil {
		t.Fatal(err)
	}
	parent := t.TempDir()
	setDACL(t, parent, "D:P(A;OICI;FA;;;"+owner+")(A;OICI;0x1301bf;;;WD)")
	var target atomic.Pointer[string]
	var exposed atomic.Bool
	stop := make(chan struct{})
	watched := make(chan struct{})
	go func() {
		defer close(watched)
		for {
			select {
			case <-stop:
				return
			default:
			}
			if path := target.Load(); path != nil && grantsTo(*path, everyone) {
				exposed.Store(true)
			}
		}
	}()
	for index := range 300 {
		child := filepath.Join(parent, fmt.Sprintf("private-%d", index))
		target.Store(&child)
		if err = MkdirPrivate(child); err != nil {
			break
		}
	}
	close(stop)
	<-watched
	if err != nil {
		t.Fatal(err)
	}
	if exposed.Load() {
		t.Fatal("a new private directory carried an inherited Everyone entry")
	}
}

func grantsTo(path string, sid *windows.SID) bool {
	descriptor, err := windows.GetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		return false
	}
	dacl, _, err := descriptor.DACL()
	if err != nil || dacl == nil {
		return false
	}
	for index := uint32(0); index < uint32(dacl.AceCount); index++ {
		var ace *windows.ACCESS_ALLOWED_ACE
		if windows.GetAce(dacl, index, &ace) == nil && (*windows.SID)(unsafe.Pointer(&ace.SidStart)).Equals(sid) {
			return true
		}
	}
	return false
}
