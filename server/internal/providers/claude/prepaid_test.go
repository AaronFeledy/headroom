package claude

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/AaronFeledy/claude-usage-widget/server/internal/usage"
)

func TestPrepaidCreditsFromUsageSpendWithoutExtraRequests(t *testing.T) {
	body := []byte(`{
		"five_hour":{"utilization":12},
		"extra_usage":{"is_enabled":true,"monthly_limit":2000,"used_credits":450},
		"spend":{
			"used":{"currency":"USD","amount_minor":450,"exponent":2},
			"limit":{"currency":"USD","amount_minor":2000,"exponent":2},
			"balance":{"currency":"USD","amount_minor":1550,"exponent":2},
			"auto_reload":{"enabled":true}
		}
	}`)
	data, err := parseUsageResponse(body, nil)
	if err != nil {
		t.Fatal(err)
	}
	if data.UsageDetails == nil || data.UsageDetails.Finances == nil || len(data.UsageDetails.Finances.Items) != 1 {
		t.Fatalf("finances = %+v", data.UsageDetails)
	}
	item := data.UsageDetails.Finances.Items[0]
	if item.PrepaidRemainingMinor == nil || *item.PrepaidRemainingMinor != 1550 {
		t.Fatalf("PrepaidRemainingMinor = %v, want 1550", item.PrepaidRemainingMinor)
	}
	if item.AutoTopUpEnabled == nil || !*item.AutoTopUpEnabled {
		t.Fatalf("AutoTopUpEnabled = %v, want true", item.AutoTopUpEnabled)
	}
	if item.ExtraUsedMinor == nil || *item.ExtraUsedMinor != 450 || item.ExtraCapMinor == nil || *item.ExtraCapMinor != 2000 {
		t.Fatalf("extra spend lost: %+v", item)
	}
}

func TestPrepaidCreditsEndpointCachesAndMergesWithExtraUsage(t *testing.T) {
	path := writeClaudeCredentials(t, credentialFixture{Access: "fixture-access", Refresh: "fixture-refresh", ExpiresAt: futureMillis(t)})
	var prepaidCalls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/usage":
			writeResponse(t, w, `{"five_hour":{"utilization":15},"extra_usage":{"is_enabled":true,"monthly_limit":1000,"used_credits":200},"spend":{"used":{"currency":"USD","amount_minor":200,"exponent":2},"limit":{"currency":"USD","amount_minor":1000,"exponent":2},"can_purchase_credits":true}}`)
		case "/api/oauth/profile":
			writeResponse(t, w, `{"account":{"uuid":"22222222-2222-2222-2222-222222222222"},"organization":{"uuid":"11111111-1111-1111-1111-111111111111"}}`)
		case "/api/oauth/organizations/11111111-1111-1111-1111-111111111111/prepaid/credits":
			prepaidCalls.Add(1)
			writeResponse(t, w, `{"amount":2500,"currency":"USD","balance":{"credits":{"currency":"USD","amount_minor":2500,"exponent":2}},"auto_reload_settings":{"enabled":false},"promo_tranches":[{"label":"Welcome credit","currency":"USD","amount":1000,"remaining_amount":750,"expires_at":"2027-01-01T00:00:00Z"}]}`)
		default:
			t.Errorf("unexpected path: %s", r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer server.Close()

	c := New(Options{CredentialsPath: path, HomeDir: t.TempDir(), HTTPClient: server.Client(), APIBaseURL: server.URL, UsageURL: server.URL + "/usage", TokenURL: server.URL + "/token"})
	first, err := c.Fetch(context.Background())
	if err != nil || first.Error != nil {
		t.Fatalf("first fetch failed: %v %v", err, first.Error)
	}
	if first.UsageDetails == nil || first.UsageDetails.Finances == nil || len(first.UsageDetails.Finances.Items) != 1 {
		t.Fatalf("finances = %+v", first.UsageDetails)
	}
	item := first.UsageDetails.Finances.Items[0]
	if item.PrepaidRemainingMinor == nil || *item.PrepaidRemainingMinor != 2500 || item.ExtraUsedMinor == nil || *item.ExtraUsedMinor != 200 || item.AutoTopUpEnabled == nil || *item.AutoTopUpEnabled {
		t.Fatalf("merged finance item = %+v", item)
	}
	if first.UsageDetails.CreditGrants == nil || len(first.UsageDetails.CreditGrants.Items) != 1 || *first.UsageDetails.CreditGrants.Items[0].RemainingMinor != 750 {
		t.Fatalf("promo grants = %+v", first.UsageDetails.CreditGrants)
	}

	// Second fetch within TTL reuses cached prepaid balance without another HTTP call.
	second, err := c.Fetch(context.Background())
	if err != nil || second.Error != nil || prepaidCalls.Load() != 1 {
		t.Fatalf("prepaidCalls = %d, want 1 (err=%v)", prepaidCalls.Load(), err)
	}
	if *second.UsageDetails.Finances.Items[0].PrepaidRemainingMinor != 2500 {
		t.Fatalf("cached prepaid lost: %+v", second.UsageDetails.Finances.Items[0])
	}

	// After fresh TTL expires, a 503 preserves stale prepaid within 15m without failing usage.
	c.bankMu.Lock()
	c.bank.prepaid.observedAt = time.Now().Add(-6 * time.Minute)
	c.bankMu.Unlock()
	staleServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/usage":
			writeResponse(t, w, `{"five_hour":{"utilization":20},"spend":{"can_purchase_credits":true}}`)
		case "/api/oauth/organizations/11111111-1111-1111-1111-111111111111/prepaid/credits":
			w.WriteHeader(http.StatusServiceUnavailable)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer staleServer.Close()
	c.apiBaseURL = staleServer.URL
	c.usageURL = staleServer.URL + "/usage"
	c.client = staleServer.Client()
	third, err := c.Fetch(context.Background())
	if err != nil || third.Error != nil || third.Auth.State != "signed_in" {
		t.Fatalf("prepaid failure degraded usage: %v %v %+v", err, third.Error, third.Auth)
	}
	if third.UsageDetails == nil || third.UsageDetails.Finances == nil || third.UsageDetails.Finances.State != usage.DetailStale {
		t.Fatalf("expected stale prepaid details: %+v", third.UsageDetails)
	}
}
