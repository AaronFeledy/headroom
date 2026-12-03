// Package providercatalog describes the eight built-in providers.
package providercatalog

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"slices"
)

type Link struct{ Label, URL string }
type Terms struct {
	ID, Text string
	Links    []Link
}

type Entry struct {
	ID, Name, Label string
	DefaultEnabled  bool
	Rank            int
	Terms           *Terms
}

var entries = [...]Entry{
	{"claude", "Claude", "Claude", true, 0, nil},
	{"codex", "Codex", "ChatGPT", true, 1, nil},
	{"cursor", "Cursor", "Cursor", true, 2, nil},
	{"grok", "Grok", "Grok", true, 3, nil},
	{"opencodego", "OpenCodeGo", "OpenCode Go", true, 4, nil},
	{"musecode", "MuseCode", "Muse Code", true, 5, nil},
	{"antigravity", "Antigravity", "Antigravity", false, 6, notice(
		"Google's Antigravity Terms forbid using Antigravity credentials in third-party software. Headroom never reads those credentials; it runs the unmodified CLI in headless mode. Google's guidance on other apps wrapping that CLI has varied. Google offers no public quota API and can suspend access for violations. Read both pages before enabling.",
		Link{"Antigravity Terms", "https://antigravity.google/terms"}, Link{"Antigravity FAQ", "https://antigravity.google/docs/faq"})},
	{"muse", "Muse", "Muse", false, 7, notice(
		"muse.ai's Terms forbid reverse engineering and bulk scraping. Its robots.txt prohibits automated collection without express written permission. There is no usage API; Headroom makes the request the site's Settings dialog makes, using your own browser sign-in for your own account. This can stop working when muse.ai changes. Read both pages before enabling.",
		Link{"Muse Terms", "https://muse.ai/terms"}, Link{"Muse robots.txt", "https://muse.ai/robots.txt"})},
}

func notice(text string, links ...Link) *Terms {
	h := sha256.New()
	fmt.Fprintf(h, "%q\n", text)
	for _, link := range links {
		fmt.Fprintf(h, "%q %q\n", link.Label, link.URL)
	}
	return &Terms{ID: hex.EncodeToString(h.Sum(nil)[:8]), Text: text, Links: links}
}

func (e Entry) copy() Entry {
	if e.Terms != nil {
		terms := *e.Terms
		terms.Links = slices.Clone(terms.Links)
		e.Terms = &terms
	}
	return e
}

// All returns the built-in providers in usage row order.
func All() []Entry {
	result := make([]Entry, len(entries))
	for i, e := range entries {
		result[i] = e.copy()
	}
	return result
}

// Lookup finds a built-in by its exact configuration ID.
func Lookup(id string) (Entry, bool) {
	for _, e := range entries {
		if e.ID == id {
			return e.copy(), true
		}
	}
	return Entry{}, false
}
