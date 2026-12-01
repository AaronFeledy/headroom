package musecode

import (
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

const maxAuthFileBytes = 1 << 20

// authFile names only the non-secret fields Headroom reads. Token fields are
// deliberately absent, so they are never decoded or kept.
type authFile struct {
	SchemaVersion int `json:"schema_version"`
	Providers     struct {
		Meta struct {
			Mechanism string `json:"mechanism"`
			Storage   string `json:"storage"`
			UserEmail string `json:"user_email"`
		} `json:"meta"`
	} `json:"providers"`
}

// mechanism is how the CLI's last sign-in authenticates.
type mechanism int

const (
	mechanismOAuth mechanism = iota
	mechanismAPIKey
)

type signIn struct {
	mechanism mechanism
	email     string
}

// readSignIn reports the recorded sign-in. A missing file or any other
// mechanism is errSignedOut.
func readSignIn(path string) (signIn, error) {
	file, err := os.Open(path)
	if errors.Is(err, fs.ErrNotExist) {
		return signIn{}, errSignedOut
	}
	if err != nil {
		return signIn{}, errAuthUnreadable
	}
	defer file.Close()
	body, err := io.ReadAll(io.LimitReader(file, maxAuthFileBytes+1))
	if err != nil || len(body) > maxAuthFileBytes {
		return signIn{}, errAuthUnreadable
	}
	var decoded authFile
	if err := json.Unmarshal(body, &decoded); err != nil {
		return signIn{}, errAuthUnreadable
	}
	meta := decoded.Providers.Meta
	switch meta.Mechanism {
	case "oauth":
		return signIn{mechanism: mechanismOAuth, email: meta.UserEmail}, nil
	case "api_key":
		return signIn{mechanism: mechanismAPIKey, email: meta.UserEmail}, nil
	default:
		return signIn{}, errSignedOut
	}
}

// authPath follows the CLI: the configured path, $MUSE_AUTH_PATH, then
// $XDG_CONFIG_HOME/muse/auth.json, then ~/.config/muse/auth.json.
func (p *Provider) authPath() string {
	if p.configured != "" {
		return expandHome(p.configured, p.environment.Home)
	}
	if path := p.environment.Env("MUSE_AUTH_PATH"); path != "" {
		return path
	}
	if config := p.environment.Env("XDG_CONFIG_HOME"); config != "" {
		return filepath.Join(config, "muse", "auth.json")
	}
	return filepath.Join(p.environment.Home, ".config", "muse", "auth.json")
}

// binaryCandidates lists the installer locations checked before PATH.
func (p *Provider) binaryCandidates() []string {
	if p.environment.GOOS == "windows" {
		if local := p.environment.Env("LOCALAPPDATA"); local != "" {
			return []string{filepath.Join(local, "Programs", "muse", "muse.cmd")}
		}
		return nil
	}
	candidates := []string{}
	if dir := p.environment.Env("MUSE_INSTALL_DIR"); dir != "" {
		candidates = append(candidates, filepath.Join(dir, "muse"))
	}
	return append(candidates, filepath.Join(p.environment.Home, ".local", "bin", "muse"))
}

func expandHome(path string, home string) string {
	switch {
	case path == "~":
		return home
	case strings.HasPrefix(path, "~/") || strings.HasPrefix(path, `~\`):
		return filepath.Join(home, path[2:])
	default:
		return path
	}
}
