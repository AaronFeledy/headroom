//go:build windows

package claude

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/AaronFeledy/claude-usage-widget/server/internal/clirun"
)

// wslHomeDiscoveryEnabled lets tests keep native Windows discovery away from
// the developer's real WSL home. Tests disable it in TestMain; production
// always leaves it enabled.
var wslHomeDiscoveryEnabled = true

var wslHomeCache struct {
	mu      sync.Mutex
	home    string
	expires time.Time
}

const wslHomeCacheTTL = 5 * time.Minute

func defaultWSLHome(ctx context.Context) string {
	if !wslHomeDiscoveryEnabled {
		return ""
	}
	now := time.Now()
	wslHomeCache.mu.Lock()
	if now.Before(wslHomeCache.expires) {
		home := wslHomeCache.home
		wslHomeCache.mu.Unlock()
		return home
	}
	wslHomeCache.mu.Unlock()

	probeCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	cmd := exec.CommandContext(probeCtx, "wsl.exe", "sh", "-lc", "printf '%s\n%s' \"$WSL_DISTRO_NAME\" \"$HOME\"")
	cmd.Env = clirun.Env(os.Environ(), nil)
	clirun.HideWindow(cmd)
	output, err := cmd.Output()
	if probeCtx.Err() != nil {
		return ""
	}
	home := ""
	if err == nil {
		lines := strings.Split(strings.ReplaceAll(string(output), "\r", ""), "\n")
		if len(lines) >= 2 && strings.TrimSpace(lines[0]) != "" && strings.TrimSpace(lines[1]) != "" {
			base := strings.TrimRight(strings.ReplaceAll(strings.TrimSpace(lines[1]), "/", `\`), `\`)
			if !strings.HasPrefix(base, `\`) {
				base = `\` + base
			}
			home = filepath.Clean(`\\wsl.localhost\` + strings.TrimSpace(lines[0]) + base)
		}
	}
	wslHomeCache.mu.Lock()
	wslHomeCache.home = home
	wslHomeCache.expires = time.Now().Add(wslHomeCacheTTL)
	wslHomeCache.mu.Unlock()
	return home
}
