package config

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"runtime"
	"strconv"
	"strings"
	"time"

	"gopkg.in/yaml.v3"
)

type rawConfig struct {
	ListenAddr   *string                      `yaml:"listen_addr"`
	AuthToken    *string                      `yaml:"auth_token"`
	PollInterval *string                      `yaml:"poll_interval"`
	SSHAccess    *bool                        `yaml:"ssh_access"`
	Providers    map[string]rawProviderConfig `yaml:"providers"`
	TLS          *string                      `yaml:"tls"`
	TLSCertFile  *string                      `yaml:"tls_cert_file"`
	TLSKeyFile   *string                      `yaml:"tls_key_file"`
}

type flagValues struct {
	EventHook      string
	ConfigPath     string
	ListenAddr     string
	AuthToken      string
	PollInterval   string
	DesktopSession bool
	CheckConfig    bool
	SSHAccess      bool
	Set            map[string]bool
	TLS            string
	TLSCertFile    string
	TLSKeyFile     string
}

func Load(ctx context.Context, opts LoadOptions) (Config, error) {
	ops := migrationOps{rename: os.Rename, symlink: os.Symlink, link: os.Link}
	if opts.ExactPath == "" || ctx.Done() == nil {
		return loadForOS(ctx, opts, runtime.GOOS, ops)
	}
	// An exact load cannot migrate or write. If a filesystem probe stalls,
	// its goroutine may finish independently of the caller's deadline.
	type result struct {
		cfg Config
		err error
	}
	done := make(chan result, 1)
	go func() {
		cfg, err := loadForOS(ctx, opts, runtime.GOOS, ops)
		done <- result{cfg, err}
	}()
	select {
	case <-ctx.Done():
		return Config{}, ctx.Err()
	case loaded := <-done:
		if err := ctx.Err(); err != nil {
			return Config{}, err
		}
		return loaded.cfg, loaded.err
	}
}

func loadForOS(ctx context.Context, opts LoadOptions, goos string, ops migrationOps) (Config, error) {
	select {
	case <-ctx.Done():
		return Config{}, fmt.Errorf("load config canceled: %w", ctx.Err())
	default:
	}

	flags, err := parseFlags(opts.Args)
	if err != nil {
		return Config{}, err
	}
	path, err := resolvePath(opts, flags, configMigration{goos: goos, ops: ops, logger: opts.Logger})
	if err != nil {
		return Config{}, err
	}

	var data []byte
	if opts.ExactPath != "" {
		data, err = ReadRegularFile(path)
	} else {
		data, err = os.ReadFile(path)
	}
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return Config{}, fmt.Errorf("read config %s: %w", path, err)
	}
	return buildConfig(data, opts, buildContext{goos: goos, path: path, flags: flags})
}

// ReadRegularFile follows config symlinks but rejects non-regular targets
// before opening them. The check cannot interrupt a stalled filesystem syscall.
func ReadRegularFile(path string) ([]byte, error) {
	info, err := os.Stat(path)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, &os.PathError{Op: "read config", Path: path, Err: os.ErrInvalid}
	}
	return os.ReadFile(path)
}

func parseFlags(args []string) (flagValues, error) {
	return parseFlagsWithOutput(args, nil)
}

func parseFlagsWithOutput(args []string, output io.Writer) (flagValues, error) {
	values := flagValues{Set: map[string]bool{}}
	fs := flag.NewFlagSet("usage-server", flag.ContinueOnError)
	if output != nil {
		fs.SetOutput(output)
	}
	fs.StringVar(&values.ConfigPath, "config", "", "path to config.yaml")
	fs.StringVar(&values.ListenAddr, "listen-addr", "", "address for the HTTP server")
	fs.StringVar(&values.AuthToken, "auth-token", "", "optional bearer token")
	fs.StringVar(&values.TLS, "tls", "", "TLS mode: auto, on, off")
	fs.StringVar(&values.TLSCertFile, "tls-cert-file", "", "TLS certificate PEM file")
	fs.StringVar(&values.TLSKeyFile, "tls-key-file", "", "TLS private key PEM file")
	fs.StringVar(&values.EventHook, "event-hook", "", "absolute path to a local executable for usage events")
	fs.StringVar(&values.PollInterval, "poll-interval", "", "provider poll interval")
	fs.BoolVar(&values.DesktopSession, "desktop-session", false, "start a private desktop TLS session")
	fs.BoolVar(&values.CheckConfig, "check-config", false, "validate configuration and exit without starting the server")
	fs.BoolVar(&values.SSHAccess, "ssh-access", false, "enable access through the private SSH Unix socket")
	if err := fs.Parse(args); err != nil {
		return flagValues{}, fmt.Errorf("parse flags: %w", err)
	}
	fs.Visit(func(f *flag.Flag) { values.Set[f.Name] = true })
	return values, nil
}

// IsNonServingArgs reports whether args select a flag mode that does not bind
// or run a managed server (--help, --check-config, or --desktop-session).
func IsNonServingArgs(args []string) bool {
	values, err := parseFlagsWithOutput(args, io.Discard)
	if errors.Is(err, flag.ErrHelp) {
		return true
	}
	return err == nil && (values.CheckConfig || values.DesktopSession)
}

func applyYAML(data []byte, path string, cfg *Config) error {
	var raw rawConfig
	if err := yaml.Unmarshal(data, &raw); err != nil {
		return fmt.Errorf("parse config %s: %w", path, errors.Join(ErrMalformedConfig, err))
	}
	return applyRaw(raw, cfg)
}

func applyRaw(raw rawConfig, cfg *Config) error {
	if raw.TLS != nil {
		cfg.TLS = *raw.TLS
	}
	if raw.TLSCertFile != nil {
		cfg.TLSCertFile = *raw.TLSCertFile
	}
	if raw.TLSKeyFile != nil {
		cfg.TLSKeyFile = *raw.TLSKeyFile
	}
	if raw.ListenAddr != nil {
		cfg.ListenAddr = *raw.ListenAddr
	}
	if raw.AuthToken != nil {
		cfg.AuthToken = *raw.AuthToken
	}
	if raw.PollInterval != nil {
		duration, err := parseDuration("poll_interval", *raw.PollInterval)
		if err != nil {
			return err
		}
		cfg.PollInterval = duration
	}
	if raw.SSHAccess != nil {
		cfg.SSHAccess = *raw.SSHAccess
	}
	for name, provider := range raw.Providers {
		if err := applyProvider(strings.ToLower(name), provider, cfg); err != nil {
			return err
		}
	}
	return nil
}

func applyEnv(env map[string]string, cfg *Config) error {
	if value := env["USAGE_TLS"]; value != "" {
		cfg.TLS = value
	}
	if value := env["USAGE_TLS_CERT_FILE"]; value != "" {
		cfg.TLSCertFile = value
	}
	if value := env["USAGE_TLS_KEY_FILE"]; value != "" {
		cfg.TLSKeyFile = value
	}
	if value := env["USAGE_LISTEN_ADDR"]; value != "" {
		cfg.ListenAddr = value
	}
	if value := env["USAGE_AUTH_TOKEN"]; value != "" {
		cfg.AuthToken = value
	}
	if value := env["USAGE_POLL_INTERVAL"]; value != "" {
		duration, err := parseDuration("USAGE_POLL_INTERVAL", value)
		if err != nil {
			return err
		}
		cfg.PollInterval = duration
	}
	if value, ok := env["USAGE_SSH_ACCESS"]; ok && value != "" {
		enabled, err := strconv.ParseBool(value)
		if err != nil {
			return fmt.Errorf("USAGE_SSH_ACCESS %q: %w", value, errors.Join(ErrInvalidConfig, err))
		}
		cfg.SSHAccess = enabled
	}
	return applyProviderEnv(env, cfg)
}

func applyProviderEnv(env map[string]string, cfg *Config) error {
	for key, value := range env {
		if strings.HasPrefix(key, "USAGE_PROVIDER_") && strings.HasSuffix(key, "_BROWSER_CREDENTIALS") {
			if value == "" {
				continue
			}
			name := providerNameFromEnv(key, "USAGE_PROVIDER_", "_BROWSER_CREDENTIALS")
			enabled, err := strconv.ParseBool(value)
			if err != nil {
				return fmt.Errorf("%s: %w", key, errors.Join(ErrInvalidConfig, err))
			}
			current := cfg.Providers[name]
			current.BrowserCredentials = enabled
			cfg.Providers[name] = current
		}
		if providerEnabledEnv(key) {
			if value == "" {
				continue
			}
			name := providerNameFromEnv(key, providerEnvPrefix, providerEnabledSuffix)
			enabled, err := strconv.ParseBool(value)
			if err != nil {
				return fmt.Errorf("%s %q: %w", key, value, errors.Join(ErrInvalidConfig, err))
			}
			current := cfg.Providers[name]
			current.Enabled = enabled
			cfg.Providers[name] = current
		}
		if strings.HasPrefix(key, "USAGE_PROVIDER_") && strings.HasSuffix(key, "_CREDENTIALS_PATH") {
			name := providerNameFromEnv(key, "USAGE_PROVIDER_", "_CREDENTIALS_PATH")
			current := cfg.Providers[name]
			current.CredentialsPath = value
			cfg.Providers[name] = current
		}
	}
	return nil
}

func applyFlags(flags flagValues, cfg *Config) error {
	cfg.EventHook = flags.EventHook
	cfg.CheckConfig = flags.CheckConfig
	if flags.Set["tls"] {
		cfg.TLS = flags.TLS
	}
	if flags.Set["tls-cert-file"] {
		cfg.TLSCertFile = flags.TLSCertFile
	}
	if flags.Set["tls-key-file"] {
		cfg.TLSKeyFile = flags.TLSKeyFile
	}
	if flags.Set["desktop-session"] {
		cfg.DesktopSession = flags.DesktopSession
	}
	if flags.Set["ssh-access"] {
		cfg.SSHAccess = flags.SSHAccess
	}
	if flags.Set["listen-addr"] {
		cfg.ListenAddr = flags.ListenAddr
	}
	if flags.Set["auth-token"] {
		cfg.AuthToken = flags.AuthToken
	}
	if flags.Set["poll-interval"] {
		duration, err := parseDuration("poll-interval", flags.PollInterval)
		if err != nil {
			return err
		}
		cfg.PollInterval = duration
	}
	return nil
}

func parseDuration(name string, value string) (time.Duration, error) {
	duration, err := time.ParseDuration(value)
	if err != nil {
		return 0, fmt.Errorf("%s %q: %w", name, value, errors.Join(ErrInvalidConfig, err))
	}
	return duration, nil
}
