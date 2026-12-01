package cursor

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/AaronFeledy/claude-usage-widget/server/internal/browsercookie"
	"github.com/AaronFeledy/claude-usage-widget/server/internal/safestorage"
	"github.com/AaronFeledy/claude-usage-widget/server/internal/usage"
	"github.com/AaronFeledy/claude-usage-widget/server/internal/winprofile"
)

type Discovery struct {
	Environment        winprofile.Environment
	Now                func() time.Time
	BrowserCredentials bool
	Unprotect          safestorage.UnprotectFunc
}

type credential struct {
	failure *usage.FetchFailure
	source  usage.AuthSource
	path    string
	cookie  string
	status  string
	engine  browsercookie.Engine
}

func defaultDiscovery() Discovery {
	home, err := os.UserHomeDir()
	if err != nil {
		home = ""
	}
	return Discovery{Environment: winprofile.Environment{GOOS: runtime.GOOS, Home: home, Env: os.Getenv}, Now: time.Now, BrowserCredentials: true}
}

func (d Discovery) files(authPath string) []credential {
	e := d.Environment
	root := e.Env("XDG_CONFIG_HOME")
	if root == "" {
		root = filepath.Join(e.Home, ".config")
	}
	cli := filepath.Join(root, "cursor", "auth.json")
	appRoot := filepath.Join(root, "Cursor")
	switch e.GOOS {
	case "darwin":
		cli = filepath.Join(e.Home, ".cursor", "auth.json")
		appRoot = filepath.Join(e.Home, "Library", "Application Support", "Cursor")
	case "windows":
		roaming := e.Env("APPDATA")
		if roaming == "" {
			roaming = filepath.Join(e.Home, "AppData", "Roaming")
		}
		appRoot = filepath.Join(roaming, "Cursor")
		cli = filepath.Join(appRoot, "auth.json")
	}
	if authPath != "" {
		cli = authPath
	}
	result := []credential{{source: usage.AuthSource{Kind: "cli", Name: "cursor-agent"}, path: cli}}
	windows := e.WindowsProfiles()
	if authPath == "" {
		for _, home := range e.WSLHomes() {
			result = append(result, credential{source: usage.AuthSource{Kind: "cli", Name: "cursor-agent (WSL)"}, path: filepath.Join(home, ".config", "cursor", "auth.json")})
		}
		for _, home := range windows {
			result = append(result, credential{source: usage.AuthSource{Kind: "cli", Name: "cursor-agent (Windows)"}, path: filepath.Join(home, "AppData", "Roaming", "Cursor", "auth.json")})
		}
	}
	result = append(result, credential{source: usage.AuthSource{Kind: "app", Name: "Cursor"}, path: filepath.Join(appRoot, "User", "globalStorage", "state.vscdb")})
	for _, home := range windows {
		result = append(result, credential{source: usage.AuthSource{Kind: "app", Name: "Cursor (Windows)"}, path: filepath.Join(home, "AppData", "Roaming", "Cursor", "User", "globalStorage", "state.vscdb")})
	}
	return result
}

func (d Discovery) readCredential(ctx context.Context, candidate credential) credential {
	candidate.status = "signed_out"
	var err error
	if candidate.source.Kind == "app" {
		var token string
		token, err = browsercookie.AppToken(ctx, candidate.path)
		if err == nil && token != "" {
			token = strings.Trim(token, "\"")
			encrypted := safestorage.IsEncrypted(token)
			if encrypted {
				if d.Environment.GOOS == "windows" {
					root := filepath.Dir(filepath.Dir(filepath.Dir(candidate.path)))
					token, err = safestorage.Decrypt(token, filepath.Join(root, "Local State"), d.Unprotect)
				} else {
					err = safestorage.ErrUnsupported
				}
				if err != nil {
					candidate.status = "encrypted"
					candidate.failure = &usage.FetchFailure{Kind: usage.FailureOther}
					return candidate
				}
			}
			candidate.cookie, err = cookieFromAccessToken(token)
			if encrypted && err != nil {
				candidate.status = "encrypted"
				candidate.failure = &usage.FetchFailure{Kind: usage.FailureOther}
				return candidate
			}
		}
	} else {
		candidate.cookie, err = readLocalCookieHeader(ctx, candidate.path)
	}
	if errors.Is(err, sql.ErrNoRows) || errors.Is(err, ErrUnauthorized) {
		return candidate
	}
	if err != nil {
		candidate.status = "unreadable"
		candidate.failure = &usage.FetchFailure{Kind: usage.FailureOther}
		return candidate
	}
	if candidate.cookie != "" {
		candidate.status = "signed_in"
	}
	return candidate
}

// browserQuery reads Cursor's web sign-in cookies.
var browserQuery = browsercookie.Query{
	Hosts:   []string{"cursor.com", "cursor.sh"},
	Domains: []string{"cursor.com", "cursor.sh"},
	Names:   []string{"WorkosCursorSessionToken", "__Secure-next-auth.session-token", "next-auth.session-token"},
}

func (d Discovery) browserFiles() []credential {
	if !d.BrowserCredentials {
		return nil
	}
	var result []credential
	for _, store := range browsercookie.Stores(d.Environment) {
		result = append(result, credential{source: usage.AuthSource{Kind: "browser", Name: store.Name}, path: store.Path, engine: store.Engine})
	}
	return result
}
