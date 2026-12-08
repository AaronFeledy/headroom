package app

import (
	"context"
	"sync"

	"github.com/AaronFeledy/claude-usage-widget/server/internal/api"
	"github.com/AaronFeledy/claude-usage-widget/server/providercli"
)

// cliReporter is a provider that runs a command-line tool and can say which.
type cliReporter interface {
	CLIStatus() providercli.Status
}

// providerCLI reports a provider's tool, or nil without one or when the
// lookup does not finish before ctx ends. It never runs under the provider
// mutex or the config lock.
func (c *providerControl) providerCLI(ctx context.Context, id string) *api.ProviderCLI {
	status, ok := c.cli.status(ctx, id)
	if !ok {
		return nil
	}
	cli := &api.ProviderCLI{Command: status.Command, State: status.State, Installable: status.Installable,
		Version: optional(status.Version), Platform: optional(status.Platform), InstallDir: optional(status.Dir)}
	if status.Installable && managedInstall(c.target.Env) {
		cli.InstallCommand = optional("headroom providers install " + id)
	}
	return cli
}

func optional(value string) *string {
	if value == "" {
		return nil
	}
	return &value
}

// cliLookups runs at most one lookup per provider at a time; a request that
// finds one running waits for its result within its own deadline. A lookup
// that outlives its request finishes on its own.
type cliLookups struct {
	reporters map[string]cliReporter
	mutex     sync.Mutex
	running   map[string]*cliLookup
}

type cliLookup struct {
	done   chan struct{}
	status providercli.Status
}

func newCLILookups(reporters map[string]cliReporter) *cliLookups {
	return &cliLookups{reporters: reporters, running: make(map[string]*cliLookup)}
}

func (l *cliLookups) status(ctx context.Context, id string) (providercli.Status, bool) {
	reporter, ok := l.reporters[id]
	if !ok {
		return providercli.Status{}, false
	}
	l.mutex.Lock()
	lookup := l.running[id]
	if lookup == nil {
		lookup = &cliLookup{done: make(chan struct{})}
		l.running[id] = lookup
		go func() {
			lookup.status = reporter.CLIStatus()
			l.mutex.Lock()
			delete(l.running, id)
			l.mutex.Unlock()
			close(lookup.done)
		}()
	}
	l.mutex.Unlock()
	select {
	case <-lookup.done:
		return lookup.status, true
	case <-ctx.Done():
		return providercli.Status{}, false
	}
}
