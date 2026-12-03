package app

import (
	"fmt"
	"log/slog"
	"strings"

	"github.com/AaronFeledy/claude-usage-widget/server/internal/api"
	"github.com/AaronFeledy/claude-usage-widget/server/internal/config"
	"github.com/AaronFeledy/claude-usage-widget/server/internal/poller"
	"github.com/AaronFeledy/claude-usage-widget/server/internal/presence"
	"github.com/AaronFeledy/claude-usage-widget/server/internal/providercatalog"
	"github.com/AaronFeledy/claude-usage-widget/server/internal/providers/antigravity"
	"github.com/AaronFeledy/claude-usage-widget/server/internal/providers/claude"
	"github.com/AaronFeledy/claude-usage-widget/server/internal/providers/codex"
	"github.com/AaronFeledy/claude-usage-widget/server/internal/providers/cursor"
	"github.com/AaronFeledy/claude-usage-widget/server/internal/providers/grok"
	"github.com/AaronFeledy/claude-usage-widget/server/internal/providers/muse"
	"github.com/AaronFeledy/claude-usage-widget/server/internal/providers/musecode"
	"github.com/AaronFeledy/claude-usage-widget/server/internal/providers/opencodego"
	"github.com/AaronFeledy/claude-usage-widget/server/internal/usage"
)

// builtPoller includes the fixed clients the API calls directly. Grok alone
// is only constructed on demand.
type builtPoller struct {
	poller *poller.Poller
	codex  *codex.Client
	claude *claude.Client
	cursor *cursor.Client
	grok   *grok.Provider
	muse   *muse.Provider
	names  []string
}

// apiOptions fills the handler fields that come from the providers.
func (b builtPoller) apiOptions(options api.Options) api.Options {
	options.Cache, options.Poller, options.Enablement = b.poller, b.poller, b.poller
	options.Cursor, options.Muse, options.Codex, options.Claude = b.cursor, b.muse, b.codex, b.claude
	return options
}

func buildPoller(cfg config.Config, logger *slog.Logger, env []string) (builtPoller, error) {
	return buildPollerWithDiagnostics(cfg, nil, logger, env)
}

func buildPollerWithCursorDiscovery(cfg config.Config, discovery *cursor.Discovery) (builtPoller, error) {
	return buildPollerWithDiagnostics(cfg, discovery, nil, nil)
}

func buildPollerWithDiagnostics(cfg config.Config, discovery *cursor.Discovery, logger *slog.Logger, env []string) (builtPoller, error) {
	providerPresence := presence.New(presence.Options{Dir: cfg.ProviderPresenceDir, Logger: logger})
	providerPoller := poller.New(poller.Options{Logger: logger, Presence: providerPresence})
	built := builtPoller{poller: providerPoller, names: []string{}}
	for name, providerCfg := range cfg.Providers {
		id := strings.ToLower(name)
		_, known := providercatalog.Lookup(id)
		if providerCfg.Enabled || (known && id != "grok") {
			if err := built.registerProvider(name, providerCfg, cfg.ResetStateDir, discovery, logger); err != nil {
				return builtPoller{}, err
			}
		}
		if id != "claude" {
			continue
		}
		for _, account := range providerCfg.Accounts {
			if !account.Enabled {
				continue
			}
			extra := claude.New(claude.Options{
				SignInCommand: managedAccountSignIn(env, account.ID),
				Logger:        logger,
				ConfigDir:     account.ConfigDir,
				Keychain:      claudeKeychain(),
				Name:          "Claude (" + account.Label + ")",
				Account:       &usage.Account{ID: account.ID, Label: account.Label},
			})
			if err := providerPoller.Register(extra, true); err != nil {
				return builtPoller{}, err
			}
			built.names = append(built.names, extra.Name())
		}
	}
	return built, nil
}

func (b *builtPoller) registerProvider(name string, cfg config.ProviderConfig, resetStateDir string, discovery *cursor.Discovery, logger *slog.Logger) error {
	provider, err := buildProvider(name, cfg, resetStateDir, logger)
	if err != nil {
		return err
	}
	switch client := provider.(type) {
	case *cursor.Client:
		if discovery != nil {
			client = cursor.NewClient(cursor.Options{AuthPath: cfg.CredentialsPath, Discovery: discovery})
			provider = client
		}
		b.cursor = client
	case *codex.Client:
		b.codex = client
	case *claude.Client:
		b.claude = client
	case *grok.Provider:
		b.grok = client
	case *muse.Provider:
		b.muse = client
	}
	if err := b.poller.Register(provider, cfg.Enabled); err != nil {
		return err
	}
	if cfg.Enabled {
		b.names = append(b.names, provider.Name())
	}
	return nil
}

func managedAccountSignIn(env []string, id string) string {
	root := ""
	for _, entry := range env {
		if key, value, ok := strings.Cut(entry, "="); ok && key == "HEADROOM_INSTALL_ROOT" {
			root = value
		}
	}
	if root != "" {
		return "headroom accounts login claude " + id
	}
	return ""
}

func buildProvider(name string, providerCfg config.ProviderConfig, resetStateDir string, logger *slog.Logger) (usage.Provider, error) {
	switch strings.ToLower(name) {
	case "claude":
		return claude.New(claude.Options{CredentialsPath: providerCfg.CredentialsPath, Keychain: claudeKeychain(), ResetStateDir: resetStateDir, Logger: logger}), nil
	case "codex":
		return codex.New(codex.Options{CredentialsPath: providerCfg.CredentialsPath, Logger: logger}), nil
	case "cursor":
		return cursor.NewClient(cursor.Options{AuthPath: providerCfg.CredentialsPath, BrowserCredentials: &providerCfg.BrowserCredentials}), nil
	case "grok":
		return grok.NewProvider(grok.Options{CredentialsPath: providerCfg.CredentialsPath, Logger: logger})
	case "opencodego":
		return opencodego.NewProvider(opencodego.Options{CredentialsPath: providerCfg.CredentialsPath}), nil
	case "musecode":
		return musecode.NewProvider(musecode.Options{CredentialsPath: providerCfg.CredentialsPath}), nil
	case "antigravity":
		return antigravity.NewProvider(antigravity.Options{}), nil
	case "muse":
		return muse.NewProvider(muse.Options{BrowserCredentials: providerCfg.BrowserCredentials}), nil
	default:
		return nil, fmt.Errorf("unknown provider %q: %w", name, config.ErrInvalidConfig)
	}
}
