//go:build windows

package providercli_test

import (
	"strings"
	"testing"

	"golang.org/x/sys/windows"

	"github.com/AaronFeledy/claude-usage-widget/server/providercli"
)

func TestCheckAncestorsAcceptsTempHome(t *testing.T) {
	f := newFixture(t)
	f.writeCopy(t, "1.5.26")
	for _, name := range []string{f.home, f.root} {
		if err := providercli.CheckAncestors(name); err != nil {
			t.Fatalf("CheckAncestors(%s) = %v", name, err)
		}
	}
}

func TestAncestorRuleHidesCopyWhenEveryoneMayDeleteChildren(t *testing.T) {
	f := newFixture(t)
	copy := f.writeCopy(t, "1.5.26")
	expectFound(t, f.search, copy)

	everyone, err := windows.CreateWellKnownSid(windows.WinWorldSid)
	if err != nil {
		t.Fatal(err)
	}
	descriptor, err := windows.GetNamedSecurityInfo(f.root, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		t.Fatal(err)
	}
	current, _, err := descriptor.DACL()
	if err != nil {
		t.Fatal(err)
	}
	const fileDeleteChild = 0x40
	updated, err := windows.ACLFromEntries([]windows.EXPLICIT_ACCESS{{
		AccessPermissions: fileDeleteChild,
		AccessMode:        windows.GRANT_ACCESS,
		Inheritance:       windows.NO_INHERITANCE,
		Trustee: windows.TRUSTEE{
			TrusteeForm:  windows.TRUSTEE_IS_SID,
			TrusteeType:  windows.TRUSTEE_IS_WELL_KNOWN_GROUP,
			TrusteeValue: windows.TrusteeValueFromSID(everyone),
		},
	}}, current)
	if err != nil {
		t.Fatal(err)
	}
	if err := windows.SetNamedSecurityInfo(f.root, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION, nil, nil, updated, nil); err != nil {
		t.Fatal(err)
	}

	expectInvisible(t, f.search)
	if err := providercli.CheckAncestors(f.root); err == nil || !strings.Contains(err.Error(), f.root+":") {
		t.Fatalf("CheckAncestors(%s) = %v; want an error naming it", f.root, err)
	}
}
