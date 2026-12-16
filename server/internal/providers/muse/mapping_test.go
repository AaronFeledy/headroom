package muse_test

import (
	"context"
	"testing"
	"time"

	"github.com/AaronFeledy/claude-usage-widget/server/internal/usage"
)

func fetchReply(t *testing.T, reply string) usage.UsageData {
	t.Helper()
	site := newSite(t)
	site.signedIn = map[string]bool{pushedValue: true}
	site.reply = reply
	provider := newProvider(t, site, providerSetup{})
	provider.SetDesktopCookie(pushedValue, "")
	data, err := provider.Fetch(context.Background())
	if err != nil || data.Error != nil {
		t.Fatalf("err=%v error=%v", err, data.Error)
	}
	return data
}

func Test_Fetch_maps_weekly_percent_reset_and_tier(t *testing.T) {
	for _, tt := range []struct {
		percent, want float64
	}{{28, 28}, {140, 100}, {-3, 0}} {
		// Given / When
		data := fetchReply(t, usageReply(tt.percent, "0", "null"))

		// Then
		reset := time.Unix(1790634838, 0).UTC()
		want := usage.Bucket{ID: "weekly", Label: "Weekly", Utilization: tt.want, ResetsAt: &reset, Measurement: usage.MeasurementPercent}
		if len(data.Buckets) != 1 || data.Buckets[0].ID != want.ID || data.Buckets[0].Label != want.Label || data.Buckets[0].Utilization != want.Utilization || data.Buckets[0].Measurement != want.Measurement || data.Buckets[0].ResetsAt == nil || !data.Buckets[0].ResetsAt.Equal(reset) {
			t.Fatalf("percent %v buckets = %+v", tt.percent, data.Buckets)
		}
		if data.Subtitle == nil || *data.Subtitle != "Muse Free" {
			t.Fatalf("subtitle = %v", data.Subtitle)
		}
	}
}

func Test_Fetch_reports_top_up_balance_as_status_meter(t *testing.T) {
	for _, tt := range []struct {
		name, label, want string
	}{
		{"formatted from micro-dollars", "null", "$2.50"},
		{"reported label", `"$2.50 left"`, "$2.50 left"},
		{"blank label", `"\u0007"`, "$2.50"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			// Given / When
			data := fetchReply(t, usageReply(3, "2500000", tt.label))

			// Then
			if len(data.Buckets) != 2 {
				t.Fatalf("buckets = %+v", data.Buckets)
			}
			extra := data.Buckets[1]
			if extra.ID != "extra" || extra.Label != "Additional tokens" || extra.Measurement != usage.MeasurementStatus || extra.StatusText == nil || *extra.StatusText != tt.want {
				t.Fatalf("extra = %+v", extra)
			}
			if data.UsageDetails == nil || data.UsageDetails.Finances == nil || len(data.UsageDetails.Finances.Items) != 1 || data.UsageDetails.Finances.Items[0].PrepaidRemainingMinor == nil || *data.UsageDetails.Finances.Items[0].PrepaidRemainingMinor != 250 {
				t.Fatalf("finances = %+v", data.UsageDetails)
			}
		})
	}
}
