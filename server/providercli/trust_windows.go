//go:build windows

package providercli

import (
	"errors"
	"os"
	"unsafe"

	"golang.org/x/sys/windows"
)

const (
	fileDeleteChild = 0x40
	// replaceRights let an account replace a directory entry.
	replaceRights = windows.DELETE | fileDeleteChild | windows.WRITE_DAC | windows.WRITE_OWNER | windows.GENERIC_ALL
	// writeRights add changing a private file or adding to a private folder.
	writeRights        = replaceRights | windows.FILE_WRITE_DATA | windows.FILE_APPEND_DATA | windows.GENERIC_WRITE
	trustedInstallerID = "S-1-5-80-956008885-3418522649-1831038044-1853292631-2271478464"
)

// checkAncestor applies rule A to one directory: no reparse point, a trusted
// owner, and no other account allowed to replace it or its entries.
func checkAncestor(directory string) error {
	info, err := os.Lstat(directory)
	if err != nil {
		return err
	}
	if isReparsePoint(directory, info) || !info.IsDir() {
		return errors.New("not a real directory")
	}
	trusted, err := trustedAccounts()
	if err != nil {
		return err
	}
	return checkSecurity(directory, trusted, trusted, replaceRights)
}

// checkPrivate applies the reader's rule B: no reparse point, owned by the
// current user, and no other account allowed to change it.
func checkPrivate(name string, kind entryKind) (os.FileInfo, error) {
	info, err := os.Lstat(name)
	if err != nil {
		return nil, err
	}
	if isReparsePoint(name, info) {
		return nil, errors.New("is a reparse point")
	}
	if err := checkKind(info, kind); err != nil {
		return nil, err
	}
	trusted, err := trustedAccounts()
	if err != nil {
		return nil, err
	}
	if err := checkSecurity(name, trusted[:1], trusted, writeRights); err != nil {
		return nil, err
	}
	return info, nil
}

func isReparsePoint(name string, info os.FileInfo) bool {
	if info.Mode()&os.ModeSymlink != 0 {
		return true
	}
	pointer, err := windows.UTF16PtrFromString(name)
	if err != nil {
		return true
	}
	attributes, err := windows.GetFileAttributes(pointer)
	return err != nil || attributes&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0
}

// trustedAccounts returns the current user first, then SYSTEM,
// Administrators, and TrustedInstaller.
func trustedAccounts() ([]*windows.SID, error) {
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return nil, err
	}
	system, err := windows.CreateWellKnownSid(windows.WinLocalSystemSid)
	if err != nil {
		return nil, err
	}
	administrators, err := windows.CreateWellKnownSid(windows.WinBuiltinAdministratorsSid)
	if err != nil {
		return nil, err
	}
	installer, err := windows.StringToSid(trustedInstallerID)
	if err != nil {
		return nil, err
	}
	return []*windows.SID{user.User.Sid, system, administrators, installer}, nil
}

// checkSecurity requires an owner from owners and a DACL in which no allow
// entry that applies to the object itself grants an account outside trusted
// any of rights. Deny entries are ignored; other entry types are refused.
func checkSecurity(name string, owners, trusted []*windows.SID, rights windows.ACCESS_MASK) error {
	descriptor, err := windows.GetNamedSecurityInfo(name, windows.SE_FILE_OBJECT, windows.OWNER_SECURITY_INFORMATION|windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		return err
	}
	owner, _, err := descriptor.Owner()
	if err != nil || owner == nil || !containsSID(owners, owner) {
		return errors.New("owned by another account")
	}
	dacl, _, err := descriptor.DACL()
	if err != nil || dacl == nil {
		return errors.New("has no access control list")
	}
	for index := uint32(0); index < uint32(dacl.AceCount); index++ {
		var entry *windows.ACCESS_ALLOWED_ACE
		if err := windows.GetAce(dacl, index, &entry); err != nil {
			return err
		}
		switch entry.Header.AceType {
		case windows.ACCESS_DENIED_ACE_TYPE:
			continue
		case windows.ACCESS_ALLOWED_ACE_TYPE:
		default:
			return errors.New("has an unsupported access entry")
		}
		if entry.Header.AceFlags&windows.INHERIT_ONLY_ACE != 0 {
			continue
		}
		sid := (*windows.SID)(unsafe.Pointer(&entry.SidStart))
		if !containsSID(trusted, sid) && entry.Mask&rights != 0 {
			return errors.New("another account may replace or change it")
		}
	}
	return nil
}

func containsSID(list []*windows.SID, sid *windows.SID) bool {
	for _, candidate := range list {
		if candidate.Equals(sid) {
			return true
		}
	}
	return false
}
