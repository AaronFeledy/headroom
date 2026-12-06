package muse

import (
	"context"
	"crypto/sha256"
	"errors"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/AaronFeledy/claude-usage-widget/server/internal/browsercookie"
	"github.com/AaronFeledy/claude-usage-widget/server/internal/usage"
)

const (
	cookieName     = "hatch_sess"
	rescanInterval = 5 * time.Minute
	maxRejected    = 32
)

// browserQuery reads only the session cookie set for muse.ai itself.
var browserQuery = browsercookie.Query{
	Hosts:            []string{"muse.ai", ".muse.ai"},
	Names:            []string{cookieName},
	UniqueRootValues: true,
}

// candidate is one place a hatch_sess value may come from. value is a secret:
// it is sent only to muse.ai and never logged, returned, or persisted.
type candidate struct {
	source usage.AuthSource
	value  string
	status string
}

func (c candidate) unreadable() bool {
	switch c.status {
	case "unreadable", "locked", "encrypted":
		return true
	default:
		return false
	}
}

// candidates lists browser sign-ins, rereading cookie databases only when one
// changed or every rescanInterval, then the desktop-pushed cookie.
func (p *Provider) candidates(ctx context.Context) []candidate {
	var stores []browsercookie.Store
	if p.browserCredentials {
		stores = browsercookie.Stores(p.environment)
	}
	now := p.now()
	changed := p.scanned.IsZero() || now.Sub(p.scanned) >= rescanInterval || len(stores) != len(p.browsers)
	for _, store := range stores {
		if p.stamps[store.Path] != browsercookie.StampOf(store.Path) || p.stamps[store.Path+"-wal"] != browsercookie.StampOf(store.Path+"-wal") {
			changed = true
		}
	}
	if changed {
		p.browsers = p.browsers[:0]
		for _, store := range stores {
			p.browsers = append(p.browsers, readStore(ctx, store, now))
			p.stamps[store.Path] = browsercookie.StampOf(store.Path)
			p.stamps[store.Path+"-wal"] = browsercookie.StampOf(store.Path + "-wal")
		}
		p.scanned = now
	}
	result := slices.Clone(p.browsers)
	if p.pushed.value != "" {
		result = append(result, p.pushed)
	}
	for index := range result {
		if result[index].value != "" && p.isRejected(result[index].value) {
			result[index].status = "expired"
		}
	}
	return result
}

func readStore(ctx context.Context, store browsercookie.Store, now time.Time) candidate {
	found := candidate{source: usage.AuthSource{Kind: "browser", Name: store.Name}, status: "signed_out"}
	if _, err := os.Stat(store.Path); errors.Is(err, os.ErrNotExist) {
		return found
	}
	read := browsercookie.Read(ctx, store, browserQuery, now)
	found.status = read.Status
	if value, ok := strings.CutPrefix(read.Cookie, cookieName+"="); ok {
		found.value = value
	}
	return found
}

func (p *Provider) isRejected(value string) bool {
	return slices.Contains(p.rejected, sha256.Sum256([]byte(value)))
}

func (p *Provider) reject(value string) {
	if p.isRejected(value) {
		return
	}
	if len(p.rejected) == maxRejected {
		p.rejected = p.rejected[1:]
	}
	p.rejected = append(p.rejected, sha256.Sum256([]byte(value)))
}
