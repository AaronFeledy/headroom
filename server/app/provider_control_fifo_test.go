//go:build linux

package app

import (
	"errors"
	"os"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	"github.com/AaronFeledy/claude-usage-widget/server/accountconfig"
)

func Test_ProviderControl_rejects_FIFO_instead_of_waiting_for_a_writer(t *testing.T) {
	control, _ := newControlFixture(t, providersOff)
	if err := os.Remove(control.target.Path); err != nil {
		t.Fatal(err)
	}
	if err := unix.Mkfifo(control.target.Path, 0o600); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		// Also let a regressed implementation blocked in open exit cleanly.
		fd, err := unix.Open(control.target.Path, unix.O_WRONLY|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
		if err == nil {
			if err := unix.Close(fd); err != nil {
				t.Error(err)
			}
		}
	})
	control.timeout = 250 * time.Millisecond
	if _, err := control.SetEnabled(t.Context(), requestMuse(t)); !errors.Is(err, accountconfig.ErrConfigUnwritable) {
		t.Fatalf("FIFO edit = %v, want config_unwritable rather than a timeout", err)
	}
}
