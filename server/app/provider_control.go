package app

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"slices"
	"sync/atomic"
	"time"

	"github.com/AaronFeledy/claude-usage-widget/server/accountconfig"
	"github.com/AaronFeledy/claude-usage-widget/server/internal/api"
	"github.com/AaronFeledy/claude-usage-widget/server/internal/config"
	"github.com/AaronFeledy/claude-usage-widget/server/internal/poller"
	"github.com/AaronFeledy/claude-usage-widget/server/internal/providercatalog"
	"github.com/AaronFeledy/claude-usage-widget/server/internal/providers/grok"
	"github.com/AaronFeledy/claude-usage-widget/server/internal/resetauto"
	"github.com/AaronFeledy/claude-usage-widget/server/internal/usage"
)

type providerControl struct {
	mutex        chan struct{}
	admission    *api.ProviderAdmission
	automation   *resetauto.Automation
	poller       *poller.Poller
	target       accountconfig.Target
	construction map[string]string
	unwritable   atomic.Bool
	grok         grokSink
	logger       *slog.Logger
	buildGrok    func(context.Context, config.ProviderConfig) (usage.Provider, error)
	edit         func(context.Context, accountconfig.Target, accountconfig.ProviderRequest) (accountconfig.ProviderEdit, error)
	timeout      time.Duration
	cli          *cliLookups
}

func newProviderControl(cfg config.Config, built builtPoller, target accountconfig.Target, opts api.Options) *providerControl {
	logger, _ := opts.Logger.(*slog.Logger)
	control := &providerControl{
		mutex: make(chan struct{}, 1), admission: &api.ProviderAdmission{}, automation: opts.Automation,
		poller: built.poller, target: target, construction: make(map[string]string),
		logger: logger, timeout: 5 * time.Second, edit: accountconfig.SetProviderEnabled, cli: newCLILookups(built.cli),
		buildGrok: func(ctx context.Context, cfg config.ProviderConfig) (usage.Provider, error) {
			return grok.NewProviderContext(ctx, grok.Options{CredentialsPath: cfg.CredentialsPath, Logger: logger})
		},
	}
	for _, entry := range providercatalog.All() {
		if entry.ID != "grok" || built.grok != nil {
			control.construction[entry.ID] = config.ProviderConstruction(cfg, entry.ID)
		}
	}
	if built.grok != nil {
		control.grok.set(built.grok)
	}
	return control
}

func (c *providerControl) Providers(ctx context.Context) []api.Provider {
	ctx, cancel := context.WithTimeout(ctx, c.timeout)
	defer cancel()
	names := c.poller.EnabledNames()
	entries := providercatalog.All()
	providers := make([]api.Provider, 0, len(entries))
	for _, entry := range entries {
		providers = append(providers, c.provider(entry, slices.Contains(names, entry.Name)))
	}
	for i := range providers {
		providers[i].CLI = c.providerCLI(ctx, providers[i].ID)
	}
	return providers
}

func (c *providerControl) provider(entry providercatalog.Entry, enabled bool) api.Provider {
	var lockedBy *string
	switch {
	case config.ProviderEnabledOverride(c.target.Env, entry.ID):
		reason := "environment"
		lockedBy = &reason
	case c.unwritable.Load():
		reason := "config_unwritable"
		lockedBy = &reason
	}
	return api.Provider{ID: entry.ID, Name: entry.Name, Enabled: enabled, LockedBy: lockedBy, Terms: api.ProviderNotice(entry.Terms)}
}

// SetEnabled commits the change under the provider mutex, then reports the
// provider's tool with what is left of the same deadline.
func (c *providerControl) SetEnabled(ctx context.Context, input api.ProviderRequest) (api.ProviderChange, error) {
	ctx, cancel := context.WithTimeout(ctx, c.timeout)
	defer cancel()
	change, err := c.setEnabled(ctx, input)
	if err != nil {
		return change, err
	}
	change.Provider.CLI = c.providerCLI(ctx, input.ID)
	return change, nil
}

func (c *providerControl) setEnabled(ctx context.Context, input api.ProviderRequest) (change api.ProviderChange, err error) {
	select {
	case <-ctx.Done():
		return api.ProviderChange{}, accountconfig.ErrConfigBusy
	case c.mutex <- struct{}{}:
		defer func() { <-c.mutex }()
	}
	if ctx.Err() != nil {
		return api.ProviderChange{}, accountconfig.ErrConfigBusy
	}
	entry, ok := providercatalog.Lookup(input.ID)
	if !ok {
		return api.ProviderChange{}, accountconfig.ErrUnknownProvider
	}
	defer func() {
		if errors.Is(err, accountconfig.ErrConfigUnwritable) {
			c.unwritable.Store(true)
		}
	}()
	request := accountconfig.ProviderRequest{
		ID: input.ID, Enabled: input.Enabled, TermsID: input.TermsID,
		RuntimeChange: c.poller.Enabled(entry.Name) != input.Enabled,
	}
	if !input.Enabled && (input.ID == resetauto.ProviderClaude || input.ID == resetauto.ProviderCodex) {
		release, err := c.admission.Acquire(ctx, true)
		if err != nil {
			return api.ProviderChange{}, accountconfig.ErrAutomaticResetUnverified
		}
		defer release()
		lock, err := c.automation.Hold(ctx)
		if err != nil {
			return api.ProviderChange{}, accountconfig.ErrAutomaticResetUnverified
		}
		if lock != nil {
			defer func() {
				if err := lock.Close(); err != nil && c.logger != nil {
					c.logger.Warn("automatic-reset guard lock cleanup failed")
				}
			}()
		}
	}
	if err := accountconfig.CheckProviderEnabled(ctx, c.target, request); err != nil {
		return api.ProviderChange{}, err
	}
	request.OffGuard = c.checkPending
	request.Construction = c.construction[input.ID]
	var candidate usage.Provider
	if input.ID == "grok" && input.Enabled && request.Construction == "" {
		cfg, err := config.Load(ctx, config.LoadOptions{Args: c.target.Args, Env: c.target.Env, Dir: c.target.Dir, ExactPath: c.target.Path})
		if err != nil {
			var fileErr *os.PathError
			switch {
			case ctx.Err() != nil:
				return api.ProviderChange{}, api.ErrProviderUnavailable
			case errors.As(err, &fileErr):
				return api.ProviderChange{}, accountconfig.ErrConfigUnreadable
			default:
				return api.ProviderChange{}, config.ErrInvalidConfig
			}
		}
		candidate, err = c.buildGrok(ctx, cfg.Providers[entry.ID])
		if err != nil || ctx.Err() != nil || candidate == nil || candidate.Name() != entry.Name {
			return api.ProviderChange{}, api.ErrProviderUnavailable
		}
		request.Construction = config.ProviderConstruction(cfg, entry.ID)
	}
	request.Apply = func(_ accountconfig.ProviderEdit) {
		if candidate != nil {
			if sink, ok := candidate.(api.GrokCredentials); ok {
				c.grok.set(sink)
			}
			// The name was validated above and this is the only registration
			// path after startup, serialized by the provider mutex.
			if err := c.poller.Register(candidate, true); err != nil {
				panic("duplicate runtime Grok registration")
			}
			c.construction[entry.ID] = request.Construction
		} else if request.RuntimeChange {
			c.poller.SetEnabled(entry.Name, input.Enabled)
		}
	}
	result, err := c.edit(ctx, c.target, request)
	if err != nil {
		return api.ProviderChange{}, err
	}
	saved := "unchanged"
	if result.Written {
		c.unwritable.Store(false)
		saved = "unconfirmed"
		if result.Durable {
			saved = "confirmed"
		}
	}
	return api.ProviderChange{Provider: c.provider(entry, input.Enabled), Changed: request.RuntimeChange, ConfigSaved: saved}, nil
}

func (c *providerControl) checkPending(id string) error {
	pending, err := c.automation.Pending(id)
	if err != nil {
		return accountconfig.ErrAutomaticResetUnverified
	}
	if pending {
		return accountconfig.ErrAutomaticResetArmed
	}
	return nil
}

type grokCredentialTarget struct{ api.GrokCredentials }
type grokSink struct {
	target atomic.Pointer[grokCredentialTarget]
}

func (s *grokSink) set(target api.GrokCredentials) {
	s.target.Store(&grokCredentialTarget{target})
}

func (s *grokSink) SetCookieHeader(cookie string) {
	if target := s.target.Load(); target != nil {
		target.SetCookieHeader(cookie)
	}
}
