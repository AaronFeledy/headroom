package cursor

import (
	"context"
	"fmt"
	"net/http"
	"sync/atomic"
	"testing"
	"time"
)

func TestPrepaidBillingPopulatesFinancesAndCaches(t *testing.T) {
	var calls atomic.Int32
	c := optionalTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == prepaidBillingPath {
			calls.Add(1)
			fmt.Fprint(w, `{"billingMode":"BILLING_MODE_PREPAID","eligible":true,"availableCents":"1850","autoTopUp":{"enabled":true,"thresholdCents":"500"}}`)
			return
		}
		http.NotFound(w, r)
	})
	now := time.UnixMilli(1793200000000).UTC()
	c.discovery.Now = func() time.Time { return now }

	first, err := c.Fetch(context.Background())
	if err != nil || first.Error != nil {
		t.Fatalf("first fetch: %v %v", err, first.Error)
	}
	if first.UsageDetails == nil || first.UsageDetails.Finances == nil || len(first.UsageDetails.Finances.Items) != 1 {
		t.Fatalf("finances = %+v", first.UsageDetails)
	}
	item := first.UsageDetails.Finances.Items[0]
	if item.PrepaidRemainingMinor == nil || *item.PrepaidRemainingMinor != 1850 || item.AutoTopUpEnabled == nil || !*item.AutoTopUpEnabled {
		t.Fatalf("prepaid item = %+v", item)
	}

	// Second call within 5 minutes reuses cache.
	if _, err := c.Fetch(context.Background()); err != nil {
		t.Fatal(err)
	}
	if calls.Load() != 1 {
		t.Fatalf("prepaid calls = %d, want 1", calls.Load())
	}
}

func TestPrepaidBillingRejectsInvalidAmounts(t *testing.T) {
	for _, body := range []string{`{}`, `{"availableCents":"-5"}`, `{"availableCents":"1.5"}`, `{"availableCents":"9007199254740992"}`} {
		if got := parsePrepaidBilling([]byte(body)); got != nil {
			t.Fatalf("accepted invalid prepaid body %s: %+v", body, got)
		}
	}
	got := parsePrepaidBilling([]byte(`{"availableCents":"0"}`))
	if got == nil || got.available == nil || *got.available != 0 {
		t.Fatalf("zero prepaid balance lost: %+v", got)
	}
}
