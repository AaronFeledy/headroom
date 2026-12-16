package opencodego

import (
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"
)

func TestConsoleBillingPopulatesPrepaidAndCaches(t *testing.T) {
	var billingCalls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/zen/go/v1/usage":
			_, _ = io.WriteString(w, `{"usage":{"rolling":{"percent":15}}}`)
		case "/console/api/billing/status":
			billingCalls.Add(1)
			if r.Header.Get("Authorization") != "Bearer console-token" || r.Header.Get("x-org-id") != "wrk_fixture" {
				t.Errorf("unexpected billing headers: auth=%q org=%q", r.Header.Get("Authorization"), r.Header.Get("x-org-id"))
			}
			_, _ = io.WriteString(w, `{"billingMode":"prepaid","balanceMicroCents":"1234567890","availableMicroCents":"1234567890"}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	home := t.TempDir()
	database := filepath.Join(localDataDirectory(home), "opencode.db")
	createConsoleTables(t, database)
	insertConsoleSignIn(t, database, consoleFixture{
		id:           "acct",
		email:        "fixture@example.com",
		url:          srv.URL + "/console",
		accessToken:  "console-token",
		refreshToken: "refresh-token",
		expiryMS:     int64Ptr(millisAt(time.Hour)),
		createdMS:    millisAt(-time.Hour),
		updatedMS:    millisAt(-time.Hour),
	}, strPtr("wrk_fixture"))
	now := fixedNow
	provider := NewProvider(Options{
		Environment: testEnvironment(t, home, nil),
		UsageURL:    srv.URL + "/zen/go/v1/usage",
		Now:         func() time.Time { return now },
	})

	first := fetch(t, provider)
	if first.Error != nil || first.UsageDetails == nil || first.UsageDetails.Finances == nil || len(first.UsageDetails.Finances.Items) != 1 {
		t.Fatalf("first fetch finances = %+v (err=%v)", first.UsageDetails, first.Error)
	}
	got := *first.UsageDetails.Finances.Items[0].PrepaidRemainingMinor
	if got != 1234 { // floor(1234567890 / 1_000_000) == 1234 cents ($12.34)
		t.Fatalf("PrepaidRemainingMinor = %d, want 1234", got)
	}

	// Within 5m TTL, cached without a second billing request.
	second := fetch(t, provider)
	if billingCalls.Load() != 1 || *second.UsageDetails.Finances.Items[0].PrepaidRemainingMinor != 1234 {
		t.Fatalf("billingCalls = %d, want 1", billingCalls.Load())
	}
}

func TestDecodeConsoleBillingBoundsAndRounding(t *testing.T) {
	if cents, ok := decodeConsoleBilling([]byte(`{"balanceMicroCents":"0"}`)); !ok || cents != 0 {
		t.Fatalf("zero = (%d, %v), want (0, true)", cents, ok)
	}
	if cents, ok := decodeConsoleBilling([]byte(`{"balanceMicroCents":1999999}`)); !ok || cents != 1 {
		t.Fatalf("floor = (%d, %v), want (1, true)", cents, ok)
	}
	for _, bad := range []string{`{}`, `{"balanceMicroCents":null}`, `{"balanceMicroCents":"-1"}`, `{"balanceMicroCents":"1.5"}`} {
		if cents, ok := decodeConsoleBilling([]byte(bad)); ok {
			t.Fatalf("accepted invalid %s as %d", bad, cents)
		}
	}
}
