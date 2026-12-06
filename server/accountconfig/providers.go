package accountconfig

import (
	"bytes"
	"context"
	"errors"
	"os"

	"github.com/AaronFeledy/claude-usage-widget/server/internal/config"
	"github.com/AaronFeledy/claude-usage-widget/server/internal/credstore"
	"github.com/AaronFeledy/claude-usage-widget/server/internal/providercatalog"
)

type Terms = providercatalog.Terms
type Link = providercatalog.Link

type Provider struct {
	ID, Name, Label string
	Enabled         bool
	DefaultEnabled  bool
	LockedBy        string
	Construction    string
	Terms           *Terms
}

type ProviderRequest struct {
	ID            string
	Enabled       bool
	TermsID       string
	RuntimeChange bool
	Construction  string
	OffGuard      func(string) error
	// Apply runs under the config lock after a visible write or a validated
	// runtime-only edit. It must not acquire this file's lock.
	Apply func(ProviderEdit)
}

type ProviderEdit struct {
	Change           Change
	Provider         Provider
	Written, Durable bool
}

type TermsRequiredError struct{ Terms *Terms }

func (*TermsRequiredError) Error() string { return "accept the provider's current terms notice first" }

// Providers lists built-in providers using the target file and server overrides.
func Providers(ctx context.Context, target Target) ([]Provider, error) {
	target, err := target.resolve()
	if err != nil {
		return nil, err
	}
	data, err := read(ctx, target.Path)
	if err != nil {
		return nil, providerFileError(err, ErrConfigUnreadable)
	}
	cfg, err := config.Check(data, target.options())
	if err != nil {
		return nil, validationError(err)
	}
	entries := providercatalog.All()
	result := make([]Provider, 0, len(entries))
	for _, entry := range entries {
		result = append(result, effectiveProvider(cfg, entry, target.Env))
	}
	return result, nil
}

func effectiveProvider(cfg config.Config, entry providercatalog.Entry, env []string) Provider {
	p := Provider{
		ID: entry.ID, Name: entry.Name, Label: entry.Label, Terms: entry.Terms, DefaultEnabled: entry.DefaultEnabled,
		Enabled: cfg.Providers[entry.ID].Enabled, Construction: config.ProviderConstruction(cfg, entry.ID),
	}
	if config.ProviderEnabledOverride(env, p.ID) {
		p.LockedBy = "environment"
	}
	return p
}

// CheckProviderEnabled checks the proposed edit on the current bytes without
// taking a file lock. SetProviderEnabled revalidates any edit under its lock.
func CheckProviderEnabled(ctx context.Context, target Target, request ProviderRequest) error {
	edit, err := inspectProviderEdit(ctx, target, request)
	if err != nil {
		return err
	}
	return checkProviderOff(request, edit.Provider.ID)
}

// SetProviderEnabled applies a validated edit to the current bytes.
func SetProviderEnabled(ctx context.Context, target Target, request ProviderRequest) (ProviderEdit, error) {
	return setProviderEnabled(ctx, target, request, credstore.UpdateFileOutcome)
}

type providerFileWriter func(context.Context, string, os.FileMode, credstore.Mutator, func(bool, bool)) (bool, error)

func setProviderEnabled(ctx context.Context, target Target, request ProviderRequest, updateFile providerFileWriter) (ProviderEdit, error) {
	edit, err := inspectProviderEdit(ctx, target, request)
	if err != nil {
		return ProviderEdit{}, err
	}
	if edit.Provider.Enabled == request.Enabled && !request.RuntimeChange {
		if err := checkProviderOff(request, edit.Provider.ID); err != nil {
			return ProviderEdit{}, err
		}
		return edit, nil
	}
	target.Path = edit.Change.Path
	var refusal error
	written, err := updateFile(ctx, target.Path, 0o600, func(data []byte) ([]byte, error) {
		edit, refusal = prepareProviderEdit(data, target, request)
		if refusal == nil {
			refusal = checkProviderOff(request, edit.Provider.ID)
		}
		if refusal != nil {
			return nil, refusal
		}
		if edit.Provider.Enabled == request.Enabled {
			return nil, credstore.ErrSkipUpdate
		}
		edit.Provider.Enabled = request.Enabled
		return edit.Change.After, nil
	}, func(written, durable bool) {
		edit.Written, edit.Durable = written, durable
		if request.Apply != nil {
			request.Apply(edit)
		}
	})
	if written {
		return edit, nil
	}
	if refusal != nil {
		return ProviderEdit{}, refusal
	}
	if err != nil {
		if errors.Is(err, credstore.ErrUpdateRead) {
			return ProviderEdit{}, providerFileError(err, ErrConfigUnreadable)
		}
		return ProviderEdit{}, providerFileError(err, ErrConfigUnwritable)
	}
	return edit, nil
}

func inspectProviderEdit(ctx context.Context, target Target, request ProviderRequest) (ProviderEdit, error) {
	if !target.ExactPath || ctx.Done() == nil {
		return readProviderEdit(ctx, target, request)
	}
	// Exact preflight cannot migrate or mutate anything. Don't hold the
	// runtime gate while a stalled read-only filesystem syscall finishes.
	type result struct {
		edit ProviderEdit
		err  error
	}
	done := make(chan result, 1)
	go func() {
		edit, err := readProviderEdit(ctx, target, request)
		done <- result{edit, err}
	}()
	select {
	case <-ctx.Done():
		return ProviderEdit{}, ErrConfigBusy
	case inspected := <-done:
		if ctx.Err() != nil {
			return ProviderEdit{}, ErrConfigBusy
		}
		return inspected.edit, inspected.err
	}
}

func readProviderEdit(ctx context.Context, target Target, request ProviderRequest) (ProviderEdit, error) {
	if _, ok := providercatalog.Lookup(request.ID); !ok {
		return ProviderEdit{}, ErrUnknownProvider
	}
	target, err := target.resolve()
	if err != nil {
		return ProviderEdit{}, err
	}
	data, err := read(ctx, target.Path)
	if err != nil {
		return ProviderEdit{}, providerFileError(err, ErrConfigUnreadable)
	}
	return prepareProviderEdit(data, target, request)
}

func prepareProviderEdit(data []byte, target Target, request ProviderRequest) (ProviderEdit, error) {
	entry, ok := providercatalog.Lookup(request.ID)
	if !ok {
		return ProviderEdit{}, ErrUnknownProvider
	}
	if config.ProviderEnabledOverride(target.Env, entry.ID) {
		return ProviderEdit{}, ErrLockedByEnvironment
	}
	doc, err := providerDocument(data)
	if err != nil {
		return ProviderEdit{}, providerLayoutError(err, request)
	}
	cfg, err := config.Check(data, target.options())
	if err != nil {
		return ProviderEdit{}, validationError(err)
	}
	current := effectiveProvider(cfg, entry, target.Env)
	if request.Enabled {
		if current.Terms != nil && (!current.Enabled || request.RuntimeChange) && request.TermsID != current.Terms.ID {
			return ProviderEdit{}, &TermsRequiredError{Terms: current.Terms}
		}
		if request.Construction != "" && request.Construction != current.Construction {
			return ProviderEdit{}, ErrRestartRequired
		}
	}
	edit := ProviderEdit{Provider: current, Change: Change{Path: target.Path}}
	if current.Enabled == request.Enabled {
		return edit, nil
	}
	after, err := editProviderDocument(doc, data, target, cfg, request)
	if err != nil {
		return ProviderEdit{}, providerLayoutError(err, request)
	}
	edit.Change.Before, edit.Change.After = bytes.Clone(data), after
	return edit, nil
}

func checkProviderOff(request ProviderRequest, id string) error {
	if !request.Enabled && request.OffGuard != nil && hasAutomaticReset(id) {
		return request.OffGuard(id)
	}
	return nil
}

func providerFileError(err, fallback error) error {
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
		return ErrConfigBusy
	}
	return fallback
}
