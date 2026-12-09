package config

import (
	"crypto/sha256"
	"fmt"
	"path/filepath"
	"strings"
)

const providerEnvPrefix = "USAGE_PROVIDER_"
const providerEnabledSuffix = "_ENABLED"

// ProviderEnabledOverride reports whether env overrides the YAML setting.
func ProviderEnabledOverride(env []string, id string) bool {
	for key, value := range parseEnv(env) {
		if value != "" && providerEnabledEnv(key) && providerNameFromEnv(key, providerEnvPrefix, providerEnabledSuffix) == id {
			return true
		}
	}
	return false
}

func providerEnabledEnv(key string) bool {
	return strings.HasPrefix(key, providerEnvPrefix) && strings.HasSuffix(key, providerEnabledSuffix)
}

// ProviderConstruction identifies the effective options a provider was built with.
func ProviderConstruction(cfg Config, id string) string {
	p := cfg.Providers[id]
	h := sha256.New()
	switch id {
	case "claude", "codex", "cursor", "grok", "opencodego", "musecode":
		fmt.Fprintf(h, "%q\n", p.CredentialsPath)
	}
	switch id {
	case "cursor", "muse":
		fmt.Fprintf(h, "%t\n", p.BrowserCredentials)
	case "claude":
		for _, a := range p.Accounts {
			fmt.Fprintf(h, "%q %q %q %t\n", a.ID, a.Label, a.ConfigDir, a.Enabled)
		}
	}
	return fmt.Sprintf("%x", h.Sum(nil))
}

// ResetAutomationDirectory follows the default config base, not --config.
func ResetAutomationDirectory(goos string, env []string) string {
	path, err := DefaultPath(goos, env)
	if err != nil {
		return ""
	}
	return filepath.Join(filepath.Dir(path), "reset-automation")
}
