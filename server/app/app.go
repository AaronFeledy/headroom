// Package app runs the Headroom usage API server in the calling process.
package app

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os/user"
	"slices"
	"time"

	"github.com/AaronFeledy/claude-usage-widget/server/accountconfig"
	"github.com/AaronFeledy/claude-usage-widget/server/internal/api"
	"github.com/AaronFeledy/claude-usage-widget/server/internal/config"
	"github.com/AaronFeledy/claude-usage-widget/server/internal/poller"
	"github.com/AaronFeledy/claude-usage-widget/server/internal/resetauto"
	"github.com/AaronFeledy/claude-usage-widget/server/internal/server"
	"github.com/AaronFeledy/claude-usage-widget/server/internal/sshaccess"
)

// Run serves until ctx is canceled or a server component fails. Args and env
// use the same syntax and precedence as the usage-server executable. Input and
// output carry the SSH stdio or private desktop-session protocols when selected.
func Run(ctx context.Context, args, env []string, logger *slog.Logger, version string,
	input io.Reader, output io.Writer) error {
	return runContext(ctx, args, env, logger, desktopSessionOptions{
		input: input, output: output, version: version,
	})
}

// Ready identifies the effective configuration after successful server startup.
type Ready struct {
	ConfigPath string
}

// RunWithReady is Run with an in-process startup acknowledgement. The callback is
// called once after configuration, provider construction, and all listeners
// succeed, before polling starts. Returning an error closes those listeners and
// aborts startup. Help and SSH stdio requests never acknowledge a server start.
func RunWithReady(ctx context.Context, args, env []string, logger *slog.Logger, version string,
	input io.Reader, output io.Writer, ready func(Ready) error) error {
	return runContext(ctx, args, env, logger, desktopSessionOptions{
		input: input, output: output, version: version, ready: ready,
	})
}

// IsNonServingArgs reports whether args select a mode that exits without
// listening as a managed server (--help, --check-config, --ssh-stdio, or
// --desktop-session), using the server's exact flag definitions so flag values
// cannot spoof a non-serving command.
func IsNonServingArgs(args []string) bool {
	stdioMode, err := sshaccess.IsStdioMode(args)
	if stdioMode || err != nil {
		return true
	}
	return config.IsNonServingArgs(args)
}

func runContext(ctx context.Context, args []string, env []string, logger *slog.Logger, desktopOptions desktopSessionOptions) error {
	desktopOptions = desktopOptions.withDefaults()
	stdioMode, err := sshaccess.IsStdioMode(args)
	if err != nil {
		return err
	}
	if stdioMode {
		if err := sshaccess.ValidatePlatform(); err != nil {
			return err
		}
		home, err := runtimeHome(desktopOptions)
		if err != nil {
			return err
		}
		return sshaccess.ServeStdio(ctx, desktopOptions.input, desktopOptions.output, home)
	}
	cfg, err := config.Load(ctx, config.LoadOptions{Args: args, Env: env, Logger: logger})
	if err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	if cfg.CheckConfig && cfg.DesktopSession {
		return fmt.Errorf("check-config and desktop-session cannot be combined: %w", config.ErrInvalidConfig)
	}
	target := accountconfig.Target{Path: cfg.ConfigPath, Args: slices.Clone(args), Env: slices.Clone(env), ExactPath: true}
	if cfg.DesktopSession {
		if cfg.SSHAccess {
			return fmt.Errorf("desktop-session and ssh-access cannot be combined: %w", config.ErrInvalidConfig)
		}
		return runDesktopSession(ctx, cfg, logger, desktopOptions, target)
	}
	if cfg.SSHAccess {
		if err := sshaccess.ValidatePlatform(); err != nil {
			return err
		}
	}
	if err := api.ValidateStartup(cfg.ListenAddr, cfg.AuthToken); err != nil {
		return err
	}
	if cfg.CheckConfig {
		_, err := fmt.Fprintf(desktopOptions.output, "config ok: %s\n", cfg.ConfigPath)
		return err
	}
	var sshListener net.Listener
	if cfg.SSHAccess {
		home, err := runtimeHome(desktopOptions)
		if err != nil {
			return err
		}
		sshListener, err = sshaccess.Listen(home)
		if err != nil {
			return err
		}
		defer sshListener.Close()
	}
	built, err := buildPoller(cfg, logger, env)
	if err != nil {
		return err
	}
	providerPoller := built.poller
	listener, err := desktopOptions.listen("tcp", cfg.ListenAddr)
	if err != nil {
		return err
	}
	listener, fingerprint, err := prepareTLS(listener, cfg, logger, desktopOptions)
	if err != nil {
		return errors.Join(err, listener.Close())
	}
	appCtx, cancelApp := context.WithCancel(ctx)
	defer cancelApp()
	handler := runtimeHandler(appCtx, cfg, built, target, api.Options{
		Logger: logger, AuthToken: cfg.AuthToken, Version: desktopOptions.version, TLSCertificateSHA256: fingerprint,
	})
	defer listener.Close()
	if err := acknowledgeReady(appCtx, desktopOptions.ready, Ready{ConfigPath: cfg.ConfigPath}); err != nil {
		return err
	}
	servers := []server.RunOptions{{Listener: listener, Handler: handler, Logger: logger, TLSCertificateSHA256: fingerprint}}
	if sshListener != nil {
		servers = append(servers, server.RunOptions{Listener: sshListener, Handler: sshProviderHandler(cfg.AuthToken, handler), Logger: logger})
	}
	return runServerAndPoller(appCtx, cancelApp, appRuntime{servers: servers, poller: providerPoller, interval: cfg.PollInterval})
}

func runDesktopSession(ctx context.Context, cfg config.Config, logger *slog.Logger, options desktopSessionOptions, target accountconfig.Target) error {
	ctx, stopParentWatch := desktopParentContext(ctx)
	defer stopParentWatch()
	prepared, err := prepareDesktopSession(ctx, cfg.ListenAddr, options)
	if err != nil {
		return err
	}
	defer prepared.listener.Close()
	cfg.AuthToken = prepared.request.Token
	built, err := buildPoller(cfg, logger, target.Env)
	if err != nil {
		return err
	}
	providerPoller := built.poller
	appCtx, cancelApp := context.WithCancel(ctx)
	defer cancelApp()
	handler := runtimeHandler(appCtx, cfg, built, target, api.Options{Logger: logger, AuthToken: cfg.AuthToken, Version: options.version})
	if err := prepared.publishIdentity(cfg.ConfigPath); err != nil {
		return err
	}
	if err := acknowledgeReady(appCtx, options.ready, Ready{ConfigPath: cfg.ConfigPath}); err != nil {
		return err
	}
	return runServerAndPoller(appCtx, cancelApp, appRuntime{
		servers:  []server.RunOptions{{Listener: prepared.listener, Handler: handler, Logger: logger}},
		poller:   providerPoller,
		interval: cfg.PollInterval,
	})
}

func runtimeHandler(ctx context.Context, cfg config.Config, built builtPoller, target accountconfig.Target, options api.Options) http.Handler {
	options.Reset = api.NewResetCore(api.ResetCoreOptions{Codex: built.codex, Claude: built.claude, Poller: built.poller, Enabled: built.poller.Enabled})
	logger, _ := options.Logger.(*slog.Logger)
	options.Automation = buildResetAutomation(ctx, cfg, logger, options.Reset, built.poller)
	control := newProviderControl(cfg, built, target, options)
	options.Admission, options.ProviderControl, options.Grok = control.admission, control, &control.grok
	return api.NewHandler(built.apiOptions(options))
}

func sshProviderHandler(token string, handler http.Handler) http.Handler {
	return api.TrustedProviderTransport(sshaccess.InjectAuthorization(token, handler))
}

// buildResetAutomation creates the one process-wide component and installs its
// post-poll observer before the poller starts.
func buildResetAutomation(ctx context.Context, cfg config.Config, logger *slog.Logger, core *api.ResetCore, providerPoller *poller.Poller) *resetauto.Automation {
	automation := resetauto.New(resetauto.Options{Dir: cfg.ResetAutomationDir, Executor: core.AutomationExecutor(), Lifetime: ctx, Logger: logger})
	providerPoller.SetAfterPoll(automation.Observe)
	return automation
}

func acknowledgeReady(ctx context.Context, ready func(Ready) error, info Ready) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if ready != nil {
		return ready(info)
	}
	return nil
}

type appRuntime struct {
	servers  []server.RunOptions
	poller   *poller.Poller
	interval time.Duration
}

func runServerAndPoller(appCtx context.Context, cancel context.CancelFunc, runtime appRuntime) error {
	defer cancel()
	errCh := make(chan error, len(runtime.servers)+1)
	go func() {
		err := runtime.poller.Run(appCtx, runtime.interval)
		if errors.Is(err, context.Canceled) {
			err = nil
		}
		errCh <- err
	}()
	for _, options := range runtime.servers {
		options := options
		go func() { errCh <- server.Run(appCtx, options) }()
	}
	first := <-errCh
	cancel()
	var shutdownErr error
	for range runtime.servers {
		if err := <-errCh; shutdownErr == nil && err != nil {
			shutdownErr = err
		}
	}
	if first != nil {
		return first
	}
	return shutdownErr
}

func runtimeHome(options desktopSessionOptions) (string, error) {
	if options.homeDir != "" {
		return options.homeDir, nil
	}
	current, err := user.Current()
	if err != nil || current.HomeDir == "" {
		return "", fmt.Errorf("resolve current account home")
	}
	return current.HomeDir, nil
}
