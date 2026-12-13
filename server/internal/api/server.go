package api

import (
	"net/http"
	"slices"
	"strings"
)

func NewHandler(opts Options) http.Handler {
	version := opts.Version
	if version == "" {
		version = DefaultVersion
	}
	core := opts.Reset
	if core == nil {
		var enabled func(string) bool
		if opts.Enablement != nil {
			enabled = opts.Enablement.Enabled
		}
		core = NewResetCore(ResetCoreOptions{Codex: opts.Codex, Claude: opts.Claude, Poller: opts.Poller, ProviderNames: opts.ProviderNames, Enabled: enabled})
	}
	h := &handler{activity: opts.Activity, cache: opts.Cache, cursor: opts.Cursor, grok: opts.Grok, muse: opts.Muse, codex: opts.Codex, poller: opts.Poller, version: version, providerNames: normalizedNames(opts.ProviderNames), reset: core, automation: opts.Automation}
	h.authToken, h.tlsFingerprint = opts.AuthToken, opts.TLSCertificateSHA256
	h.claude = opts.Claude
	h.enablement, h.providerControl, h.admission = opts.Enablement, opts.ProviderControl, opts.Admission
	return chain(opts, h)
}

func normalizedNames(names []string) []string {
	seen := map[string]bool{}
	out := make([]string, 0, len(names))
	for _, name := range names {
		trimmed := strings.TrimSpace(name)
		key := strings.ToLower(trimmed)
		if trimmed != "" && !seen[key] {
			seen[key] = true
			out = append(out, trimmed)
		}
	}
	slices.SortFunc(out, func(a string, b string) int { return strings.Compare(strings.ToLower(a), strings.ToLower(b)) })
	return out
}
