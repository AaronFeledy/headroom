//go:build !windows

package cli

import (
	"os"
	"os/signal"
	"syscall"
)

func watchTerminalResize(live bool) (<-chan struct{}, func()) {
	if !live {
		return nil, func() {}
	}
	signals := make(chan os.Signal, 1)
	signal.Notify(signals, syscall.SIGWINCH)
	events := make(chan struct{}, 1)
	done := make(chan struct{})
	go func() {
		defer close(events)
		for {
			select {
			case <-done:
				return
			case <-signals:
				select {
				case events <- struct{}{}:
				default:
				}
			}
		}
	}()
	return events, func() {
		signal.Stop(signals)
		close(done)
	}
}
