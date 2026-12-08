//go:build windows

package providertool_test

import (
	"context"
	"testing"

	"github.com/AaronFeledy/claude-usage-widget/packaging/headroom-manager/contract"
	"github.com/AaronFeledy/claude-usage-widget/packaging/headroom-manager/internal/providertool"
)

func TestWindowsInstallCarriesThePrivateACL(t *testing.T) {
	e := newEnv(t, windowsAMD64)
	e.publish(e.release("1.5.26", []byte("MZ synthetic agy\n")))
	result, err := e.installer(providertool.Hooks{}).Install(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if err = contract.SecurePrivateDirectory(e.dir(), false); err != nil {
		t.Errorf("platform folder: %v", err)
	}
	if err = contract.SecurePrivateFile(result.Path, false); err != nil {
		t.Errorf("agy.exe: %v", err)
	}
}
