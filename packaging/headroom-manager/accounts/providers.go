package accounts

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"strings"
	"text/tabwriter"

	"github.com/AaronFeledy/claude-usage-widget/server/accountconfig"
	"github.com/AaronFeledy/claude-usage-widget/server/providercli"
)

// RunProviders changes built-in provider settings in this computer's server config.
func RunProviders(ctx context.Context, options Options) error {
	o := options.defaults()
	c, err := parseProviders(o.Args)
	if errors.Is(err, flag.ErrHelp) {
		_, err = io.WriteString(o.Stdout, providerUsage)
		return err
	}
	if err != nil {
		return err
	}
	// These act on this computer's CLI copy, never on a server config.
	switch c.action {
	case "install":
		return o.runInstall(ctx, c)
	case "uninstall":
		return o.runUninstall(ctx, c)
	case "login":
		return o.runToolSignIn(ctx, c)
	}
	target, record, err := o.target(c.config)
	if err != nil {
		return err
	}
	if c.action == "list" {
		return o.listProviders(ctx, target)
	}
	return o.changeProvider(ctx, selection{target: target, record: record}, c)
}

func (o Options) listProviders(ctx context.Context, target accountconfig.Target) error {
	providers, err := accountconfig.Providers(ctx, target)
	if err != nil {
		return err
	}
	table := tabwriter.NewWriter(o.Stdout, 0, 0, 2, ' ', 0)
	fmt.Fprintf(table, "Config: %s\nID\tPROVIDER\tSTATE\tNOTE\n", target.Path)
	for _, provider := range providers {
		var notes []string
		if !provider.DefaultEnabled {
			notes = append(notes, "opt-in")
		}
		if provider.Terms != nil {
			notes = append(notes, "needs --accept-terms")
		}
		if provider.LockedBy == "environment" {
			notes = append(notes, "set by "+providerEnabledVariable(provider.ID))
		}
		fmt.Fprintf(table, "%s\t%s\t%s\t%s\n", provider.ID, provider.Label, onOff(provider.Enabled), strings.Join(notes, "; "))
	}
	return table.Flush()
}

func providerEnabledVariable(id string) string {
	return "USAGE_PROVIDER_" + strings.ToUpper(id) + "_ENABLED"
}

func providerLabel(id string) string {
	switch id {
	case "codex":
		return "ChatGPT"
	case "opencodego":
		return "OpenCode Go"
	case "musecode":
		return "Muse Code"
	default:
		return strings.ToUpper(id[:1]) + id[1:]
	}
}

type providerEnvironmentError struct{ id string }

func (e providerEnvironmentError) Error() string {
	return fmt.Sprintf("%s is set by %s on the server; change it there.", providerLabel(e.id), providerEnabledVariable(e.id))
}

func (providerEnvironmentError) Unwrap() error { return accountconfig.ErrLockedByEnvironment }

func onOff(enabled bool) string {
	if enabled {
		return "on"
	}
	return "off"
}

func (o Options) changeProvider(ctx context.Context, selected selection, c providerCommand) (runErr error) {
	defer func() {
		if errors.Is(runErr, accountconfig.ErrLockedByEnvironment) {
			runErr = providerEnvironmentError{id: c.id}
		}
	}()
	request := accountconfig.ProviderRequest{ID: c.id, Enabled: c.action == "enable"}
	guarded := !request.Enabled && (c.id == "claude" || c.id == "codex")
	label := ""
	if guarded {
		label = providerLabel(c.id)
		request.OffGuard = accountconfig.AutomaticResetGuard(o.Env)
		if err := accountconfig.CheckProviderEnabled(ctx, selected.target, request); err != nil {
			switch {
			case errors.Is(err, accountconfig.ErrAutomaticResetArmed):
				return fmt.Errorf("An automatic reset is armed for %s. Cancel it in the Headroom app first.", label)
			case errors.Is(err, accountconfig.ErrAutomaticResetUnverified):
				return fmt.Errorf("Headroom couldn't read its automatic-reset state, so it can't confirm nothing is armed for %s.", label)
			default:
				return err
			}
		}
		// The CLI checks once, using its own environment, never after a restart.
		request.OffGuard = nil
	}
	if request.Enabled {
		offer, err := o.offerBeforeEnable(ctx, selected.target, c)
		if err != nil {
			return err
		}
		if ctxErr := ctx.Err(); ctxErr != nil {
			return ctxErr
		}
		defer func() {
			switch {
			case runErr != nil:
			case offer.err != nil:
				runErr = offer.err
			case offer.followUp != "":
				_, runErr = fmt.Fprintln(o.Stdout, offer.followUp)
			}
		}()
	}
	edit, err := accountconfig.SetProviderEnabled(ctx, selected.target, request)
	var terms *accountconfig.TermsRequiredError
	if errors.As(err, &terms) {
		if !c.acceptTerms {
			fmt.Fprintln(o.Stderr, terms.Terms.Text)
			for _, link := range terms.Terms.Links {
				fmt.Fprintf(o.Stderr, "%s: %s\n", link.Label, link.URL)
			}
			return errors.New("Re-run with --accept-terms to turn it on.")
		}
		request.TermsID = terms.Terms.ID
		edit, err = accountconfig.SetProviderEnabled(ctx, selected.target, request)
	}
	if err != nil {
		return err
	}
	if guarded {
		defer func() {
			warning := fmt.Sprintf("If an automatic reset is armed for %s on a running server, cancel it there first.", label)
			if runErr != nil {
				runErr = fmt.Errorf("%w\n%s", runErr, warning)
				return
			}
			_, runErr = fmt.Fprintln(o.Stdout, warning)
		}()
	}
	if !edit.Written {
		_, err := fmt.Fprintf(o.Stdout, "Already %s.\n", onOff(request.Enabled))
		return err
	}
	return o.finishProviderChange(ctx, selected, edit)
}

// offerBeforeEnable offers the provider's CLI once the enable is known to be
// allowed, so a restarted server's first poll finds an installed copy. A terms
// notice still to accept is left to the enable, which shows it.
func (o Options) offerBeforeEnable(ctx context.Context, target accountconfig.Target, c providerCommand) (toolOffer, error) {
	tool, ok := providercli.Lookup(c.id)
	if !ok {
		return toolOffer{}, nil
	}
	request := accountconfig.ProviderRequest{ID: c.id, Enabled: true}
	err := accountconfig.CheckProviderEnabled(ctx, target, request)
	var terms *accountconfig.TermsRequiredError
	if errors.As(err, &terms) {
		if !c.acceptTerms {
			return toolOffer{}, nil
		}
		request.TermsID = terms.Terms.ID
		err = accountconfig.CheckProviderEnabled(ctx, target, request)
	}
	if err != nil {
		return toolOffer{}, err
	}
	return o.offerTool(ctx, c, tool), nil
}

func (o Options) finishProviderChange(ctx context.Context, selected selection, edit accountconfig.ProviderEdit) error {
	if !edit.Durable {
		fmt.Fprintln(o.Stderr, "Warning: saved the provider setting, but could not confirm it is safely on disk.")
	}
	outcome, err := o.restart(ctx, selected, edit.Change)
	if err != nil {
		var failed *restartError
		if errors.As(err, &failed) {
			failed.card = "the provider's card"
		}
		return err
	}
	restartStep := renderRestart(outcome, selected.record, edit.Change.Path)
	if outcome == desktopBusy {
		restartStep = "The change is saved. Restart the server that reads this config file to apply it. Quit and reopen Headroom once it is no longer busy, but only if the desktop app owns that server."
	}
	_, err = fmt.Fprintf(o.Stdout, "Turned %s %s.\n%s\n", edit.Provider.Label, onOff(edit.Provider.Enabled), restartStep)
	return err
}
