package activity

import (
	"context"
	"encoding/json"
	"path/filepath"
	"time"

	"github.com/AaronFeledy/claude-usage-widget/server/internal/clirun"
	"github.com/AaronFeledy/claude-usage-widget/server/internal/usage"
)

func (s *Store) deliver(ctx context.Context, d usage.UsageData, at time.Time, events []usage.Event) {
	if !filepath.IsAbs(s.hook) || ctx.Err() != nil {
		return
	}
	key := d.RowKey()
	s.mu.Lock()
	if at.Sub(s.lastHook[key]) < time.Minute {
		s.mu.Unlock()
		return
	}
	s.lastHook[key] = at
	s.mu.Unlock()
	provider := d.ProviderType
	if provider == "" {
		provider = d.ProviderName
	}
	payload, _ := json.Marshal(events)
	cmd := clirun.Command{Path: s.hook, Timeout: 5 * time.Second, Env: []string{
		"HEADROOM_PROVIDER=" + provider, "HEADROOM_EVENTS=" + string(payload),
	}}
	result, err := s.run(ctx, cmd)
	if (err != nil || result.ExitCode != 0) && s.logger != nil {
		s.logger.Warn("Usage event hook failed.")
	}
}
