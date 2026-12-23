package claude

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"github.com/AaronFeledy/claude-usage-widget/server/internal/usage"
)

type storeCandidate struct {
	store   credentialStore
	key     string
	source  credentialSource
	checked usage.AuthChecked
}

func (c *Client) credentialCandidates(ctx context.Context) []storeCandidate {
	opts := c.paths
	file := func(path string, source credentialSource) storeCandidate {
		store := fileStore{path: path, source: source, lockConfig: c.lockConfig, warn: func(err error) { c.refreshLog.SavedWithError(path, err) }}
		if source == credentialSourceClaude && filepath.Base(path) == ".credentials.json" {
			store.claudeCodeDir = filepath.Dir(path)
		}
		return storeCandidate{store: store, key: path, source: source, checked: usage.AuthChecked{Kind: "cli", Name: credentialSourceName(path, source)}}
	}
	if opts.configuredPath != "" {
		return []storeCandidate{file(expandHome(opts.configuredPath, opts.homeDir), credentialSourceClaude)}
	}
	var candidates []storeCandidate
	if c.goos == "darwin" && c.keychain != nil {
		service := keychainService(opts.configDir)
		alternate := ""
		if opts.configDir != "" {
			toggled := opts.configDir + "/"
			if strings.HasSuffix(opts.configDir, "/") {
				toggled = strings.TrimRight(opts.configDir, "/")
			}
			alternate = accountKeychainService(toggled)
		}
		candidates = append(candidates, storeCandidate{store: keychainStore{keychain: c.keychain, service: service, alternate: alternate}, key: service, source: credentialSourceClaude, checked: usage.AuthChecked{Kind: "keychain", Name: "Claude Code"}})
	}
	dir := opts.configDir
	if dir == "" {
		dir = filepath.Join(homeDir(opts.homeDir), ".claude")
	}
	candidates = append(candidates, file(filepath.Join(dir, ".credentials.json"), credentialSourceClaude))
	if opts.configDir != "" {
		return candidates
	}
	wslHome := ""
	if c.goos == "windows" {
		wslHome = opts.wslHomeDir
		if wslHome == "" {
			wslHome = defaultWSLHome(ctx)
		}
		if wslHome != "" {
			candidate := file(filepath.Join(wslHome, ".claude", ".credentials.json"), credentialSourceClaude)
			candidate.checked.Name = "Claude Code (WSL)"
			candidates = append(candidates, candidate)
		}
	}
	candidates = append(candidates, file(openCodePath(opts, wslHome), credentialSourceOpenCode))
	return candidates
}

func (c *Client) loadCredentials(ctx context.Context) (resolved *credentials, err error) {
	var checked []usage.AuthChecked
	defer func() {
		c.stateMu.Lock()
		c.loaded = resolved
		c.checked = checked
		c.stateMu.Unlock()
	}()
	var keychainErr error
	candidates := c.credentialCandidates(ctx)
	for index, candidate := range candidates {
		snapshot, loadErr := candidate.store.load(ctx)
		entry := candidate.checked
		entry.Status = "unreadable"
		switch {
		case errors.Is(loadErr, ErrCredentialsMissing):
			entry.Status = "signed_out"
		case errors.Is(loadErr, ErrKeychainLocked):
			entry.Status = "locked"
		}
		checked = append(checked, entry)
		switch {
		case errors.Is(loadErr, ErrCredentialsMissing):
			continue
		case keychainAccessError(loadErr):
			keychainErr = loadErr
			continue
		case loadErr != nil:
			return nil, loadErr
		}
		parsed, parseErr := parseCredentials(candidate.key, candidate.source, snapshot)
		if parseErr != nil {
			return nil, parseErr
		}
		parsed.store = candidate.store
		parsed.candidates = candidates[:index+1]
		parsed.rediscover = keychainErr != nil || index > 0
		checked[len(checked)-1].Status = "signed_in"
		return parsed, nil
	}
	if keychainErr != nil {
		return nil, keychainErr
	}
	return nil, ErrCredentialsMissing
}

func (c *Client) currentCredentials(ctx context.Context) (*credentials, error) {
	c.stateMu.Lock()
	loaded := c.loaded
	c.stateMu.Unlock()
	if loaded != nil {
		return loaded, nil
	}
	return c.loadCredentials(ctx)
}

func (c *Client) ensureFreshCredentials(ctx context.Context, creds *credentials) (*credentials, error) {
	if creds.rediscover {
		var err error
		creds, err = c.loadCredentials(ctx)
		if err != nil {
			return nil, err
		}
	} else if ks, ok := creds.store.(keychainStore); ok {
		current, err := ks.load(ctx)
		if err != nil {
			creds, err = c.loadCredentials(ctx)
			if err != nil {
				return nil, err
			}
		} else if !bytes.Equal(current.Data, creds.snapshot.Data) {
			parsed, parseErr := parseCredentials(creds.path, creds.source, current)
			if parseErr != nil {
				c.stateMu.Lock()
				c.loaded = nil
				c.checked = []usage.AuthChecked{{Kind: "keychain", Name: "Claude Code", Status: "unreadable"}}
				c.stateMu.Unlock()
				return nil, parseErr
			}
			parsed.store = ks
			parsed.candidates = creds.candidates
			c.stateMu.Lock()
			c.loaded = parsed
			c.checked = []usage.AuthChecked{{Kind: "keychain", Name: "Claude Code", Status: "signed_in"}}
			c.stateMu.Unlock()
			creds = parsed
		}
	} else {
		unchanged, err := creds.store.unchanged(ctx, creds.snapshot)
		if err != nil || !unchanged {
			creds, err = c.loadCredentials(ctx)
			if err != nil {
				return nil, err
			}
		}
	}
	if creds.expiresAt.After(time.Now().UTC().Add(expirySkew)) {
		return creds, nil
	}
	if err := c.refreshCredentials(ctx, creds, refreshModeProactive); err != nil {
		return nil, err
	}
	return c.currentCredentials(ctx)
}

func (c *Client) credentialEpoch(creds *credentials) *string {
	if creds == nil {
		return nil
	}
	return usage.CredentialEpoch(c.name, creds.path, fmt.Sprint(creds.source), creds.accessToken)
}

// PeekCredentialEpoch inspects the candidate stores resolved by the last
// loadCredentials call without mutating client state, refreshing tokens, or
// making network requests. Background checks (interactive=false) skip macOS
// Keychain subprocesses and rely on stat checks for the active file store;
// candidate paths are reused so Windows never spawns wsl.exe here.
func (c *Client) PeekCredentialEpoch(ctx context.Context, interactive bool) *string {
	c.stateMu.Lock()
	loaded := c.loaded
	c.stateMu.Unlock()
	if loaded == nil {
		return nil
	}
	for _, candidate := range loaded.candidates {
		if epoch, stop := c.peekCandidate(ctx, candidate, loaded, interactive); stop {
			return epoch
		}
	}
	return nil
}

func (c *Client) peekCandidate(ctx context.Context, candidate storeCandidate, loaded *credentials, interactive bool) (*string, bool) {
	isLoaded := candidate.key == loaded.path && candidate.source == loaded.source
	switch store := candidate.store.(type) {
	case keychainStore:
		if !interactive {
			return nil, false
		}
	case fileStore:
		if isLoaded {
			if unchanged, err := store.unchanged(ctx, loaded.snapshot); err == nil && unchanged {
				return c.credentialEpoch(loaded), true
			}
		}
	default:
		return nil, false
	}
	snapshot, err := candidate.store.load(ctx)
	if err != nil {
		if errors.Is(err, ErrCredentialsMissing) || keychainAccessError(err) {
			return nil, false
		}
		return nil, true
	}
	parsed, err := parseCredentials(candidate.key, candidate.source, snapshot)
	if err != nil {
		return nil, true
	}
	return c.credentialEpoch(parsed), true
}

func expandConfigDir(path, home string) string {
	if path == "~" {
		return homeDir(home)
	}
	if strings.HasPrefix(path, "~/") || strings.HasPrefix(path, `~\`) {
		return homeDir(home) + path[1:]
	}
	return path
}
