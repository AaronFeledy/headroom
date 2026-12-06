package poller

import (
	"testing"

	"github.com/AaronFeledy/claude-usage-widget/server/internal/providercatalog"
)

func Test_Catalog_matches_usage_rank(t *testing.T) {
	entries := providercatalog.All()
	if len(entries) != len(providerRank) {
		t.Fatalf("catalog has %d entries; usage has %d", len(entries), len(providerRank))
	}
	for i, entry := range entries {
		rank, ok := providerRank[providerKey(entry.Name)]
		if !ok || rank != i || entry.Rank != i {
			t.Errorf("%s: catalog rank %d at position %d, usage rank %d (present=%v)", entry.Name, entry.Rank, i, rank, ok)
		}
	}
}
