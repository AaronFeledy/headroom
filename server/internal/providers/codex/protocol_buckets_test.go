package codex

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func Test_parseUsage_emits_buckets_matching_legacy_header(t *testing.T) {
	// Given
	body := []byte(`{"rate_limit":{"primary_window":{"used_percent":12.5,"reset_at":1783872000},"secondary_window":{"used_percent":80,"reset_at":1784476800}}}`)

	// When
	data, err := parseUsage(body, baseUsage())

	// Then
	if err != nil {
		t.Fatalf("parseUsage returned error: %v", err)
	}
	if len(data.Buckets) != 2 {
		t.Fatalf("Buckets = %#v, want session and weekly", data.Buckets)
	}
	session, weekly := data.Buckets[0], data.Buckets[1]
	if session.ID != "session" || session.Label != data.PrimaryLabel || session.Utilization != data.Current.Utilization {
		t.Fatalf("session bucket = %#v, current = %#v label = %q", session, data.Current, data.PrimaryLabel)
	}
	if weekly.ID != "weekly" || weekly.Label != data.SecondaryLabel || weekly.Utilization != data.Weekly.Utilization {
		t.Fatalf("weekly bucket = %#v, weekly header = %#v label = %q", weekly, data.Weekly, data.SecondaryLabel)
	}
	if session.ResetsAt == nil || !session.ResetsAt.Equal(time.Unix(1783872000, 0).UTC()) {
		t.Fatalf("session ResetsAt = %v", session.ResetsAt)
	}
}

func Test_parseUsage_omits_absent_windows_but_keeps_zero_usage(t *testing.T) {
	tests := []struct {
		name, rateLimit string
		ids, labels     []string
	}{
		{"weekly only primary", `{"primary_window":{"used_percent":42,"limit_window_seconds":604800},"secondary_window":null}`, []string{"weekly"}, []string{"Weekly"}},
		{"weekly only secondary", `{"primary_window":null,"secondary_window":{"used_percent":42,"limit_window_seconds":604800}}`, []string{"weekly"}, []string{"Weekly"}},
		{"real zero session", `{"primary_window":{"used_percent":0,"limit_window_seconds":18000},"secondary_window":{"used_percent":42,"limit_window_seconds":604800}}`, []string{"session", "weekly"}, []string{"5-Hour", "Weekly"}},
		{"session only", `{"primary_window":{"used_percent":0,"limit_window_seconds":18000}}`, []string{"session"}, []string{"5-Hour"}},
		{"no windows", `{"primary_window":null,"secondary_window":null}`, nil, nil},
		// A secondary window without a duration must keep its reported position
		// so the weekly meter the reset action depends on is never mislabelled.
		{"undated secondary only", `{"primary_window":null,"secondary_window":{"used_percent":42}}`, []string{"weekly"}, []string{"Weekly"}},
		{"undated primary only", `{"primary_window":{"used_percent":42},"secondary_window":null}`, []string{"session"}, []string{"5-Hour"}},
		{"session duration reported as secondary", `{"primary_window":null,"secondary_window":{"used_percent":42,"limit_window_seconds":18000}}`, []string{"session"}, []string{"5-Hour"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			data, err := parseUsage([]byte(`{"rate_limit":`+tt.rateLimit+`}`), baseUsage())
			if err != nil {
				t.Fatal(err)
			}
			if len(data.Buckets) != len(tt.ids) {
				t.Fatalf("buckets = %+v, want %v", data.Buckets, tt.ids)
			}
			for i, bucket := range data.Buckets {
				if bucket.ID != tt.ids[i] || bucket.Label != tt.labels[i] {
					t.Fatalf("bucket %d = %+v, want %s / %s", i, bucket, tt.ids[i], tt.labels[i])
				}
			}
			if data.ShowSecondary != (len(tt.ids) > 1) {
				t.Fatal("legacy secondary visibility does not match returned windows")
			}
			if len(tt.ids) == 1 && tt.ids[0] == "weekly" && (data.PrimaryLabel != "Weekly" || data.Current.Utilization != 42 || data.Weekly.Utilization != 42) {
				t.Fatal("weekly-only legacy header must show the actual weekly window")
			}
		})
	}
}

func Test_parseUsage_normalizes_rate_limit_reset_credits(t *testing.T) {
	tests := []struct {
		name     string
		metadata string
		want     *int64
	}{
		{name: "positive", metadata: `{"available_count":3}`, want: int64Pointer(3)},
		{name: "known zero", metadata: `{"available_count":0}`, want: int64Pointer(0)},
		{name: "largest desktop safe integer", metadata: `{"available_count":9007199254740991}`, want: int64Pointer(9007199254740991)},
		{name: "missing", metadata: ""},
		{name: "null", metadata: `null`},
		{name: "missing count", metadata: `{}`},
		{name: "null count", metadata: `{"available_count":null}`},
		{name: "wrong shape", metadata: `[]`},
		{name: "negative", metadata: `{"available_count":-1}`},
		{name: "fractional", metadata: `{"available_count":1.5}`},
		{name: "numeric string", metadata: `{"available_count":"2"}`},
		{name: "beyond desktop safe integer", metadata: `{"available_count":9007199254740992}`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			root := map[string]json.RawMessage{
				"rate_limit": json.RawMessage(`{"primary_window":{"used_percent":12.5}}`),
			}
			if tt.metadata != "" {
				root["rate_limit_reset_credits"] = json.RawMessage(tt.metadata)
			}
			body, err := json.Marshal(root)
			if err != nil {
				t.Fatalf("marshal fixture: %v", err)
			}
			data, err := parseUsage(body, baseUsage())
			if err != nil {
				t.Fatalf("parseUsage returned error: %v", err)
			}
			if tt.want == nil {
				if data.RateLimitResetCredits != nil {
					t.Fatalf("RateLimitResetCredits = %+v, want nil", data.RateLimitResetCredits)
				}
				return
			}
			if data.RateLimitResetCredits == nil || data.RateLimitResetCredits.AvailableCount != *tt.want {
				t.Fatalf("RateLimitResetCredits = %+v, want available_count %d", data.RateLimitResetCredits, *tt.want)
			}
		})
	}
}

func Test_accountFingerprint_is_stable_trimmed_and_opaque(t *testing.T) {
	first := accountFingerprint(" account-123 ")
	second := accountFingerprint("account-123")
	if first == nil || second == nil || *first != *second || len(*first) != 64 || strings.Contains(*first, "account-123") {
		t.Fatalf("accountFingerprint() = %v and %v, want matching opaque SHA-256 values", first, second)
	}
	if accountFingerprint("  ") != nil {
		t.Fatal("accountFingerprint(blank) must be nil")
	}
	if !matchesAccountFingerprint(" account-123 ", *first) || matchesAccountFingerprint("other-account", *first) {
		t.Fatal("matchesAccountFingerprint must accept only the normalized source account")
	}
}

func int64Pointer(value int64) *int64 { return &value }

func TestNamedMetersPreserveBaseHeaders(t *testing.T) {
	data, err := parseUsage([]byte(`{
   "rate_limit":{"primary_window":{"used_percent":41,"limit_window_seconds":604800}},
   "additional_rate_limits":[
     {"limit_name":"Spark","metered_feature":"codex_bengalfox","rate_limit":{"primary_window":{"used_percent":0,"limit_window_seconds":18000,"reset_at":1783872000},"secondary_window":{"used_percent":93,"limit_window_seconds":604800}}},
     {"limit_name":"Unknown","rate_limit":{"primary_window":{"used_percent":11,"limit_window_seconds":1}}},
     {"limit_name":"Bad","rate_limit":{"primary_window":{"limit_window_seconds":18000}}},
     {"limit_name":"Broken","rate_limit":false}],
   "credits":{"has_credits":true,"balance":"12.50"}
 }`), baseUsage())
	if err != nil || len(data.Buckets) != 4 || data.Current.Utilization != 41 || data.Weekly.Utilization != 41 || data.ShowSecondary {
		t.Fatalf("meters: %+v err: %v", data, err)
	}
	for i, id := range []string{"credits", "session_codex_bengalfox", "weekly", "weekly_codex_bengalfox"} {
		if data.Buckets[i].ID != id {
			t.Fatal(data.Buckets)
		}
	}
	credit, session := data.Buckets[0], data.Buckets[1]
	if credit.Measurement != "status" || *credit.StatusText != "12.5 credits left" || session.ResetsAt.Sub(*session.StartsAt) != 5*time.Hour {
		t.Fatal(data.Buckets)
	}
}

func TestThirtyDayAndOptionalMeterBounds(t *testing.T) {
	const window = `{"used_percent":37,"limit_window_seconds":2592000,"reset_at":1783872000}`
	var limits []string
	for i := 'a'; i <= 'z'; i++ {
		limits = append(limits, `{"limit_name":"`+string(i)+`","rate_limit":{"primary_window":`+window+`}}`)
	}
	data, err := parseUsage([]byte(`{"rate_limit":{"primary_window":`+window+`},"credits":{"has_credits":false,"balance":"0"},"additional_rate_limits":[`+strings.Join(limits, ",")+`]}`), baseUsage())
	if err != nil || len(data.Buckets) != 12 || data.Buckets[0].ID != "monthly" || data.Weekly.ResetsAt != nil || data.Buckets[0].ResetsAt.Sub(*data.Buckets[0].StartsAt) != 30*24*time.Hour {
		t.Fatal(data.Buckets, err)
	}
}

func TestNamedMetersLeaveRoomForCredits(t *testing.T) {
	const limit = `{"rate_limit":{"primary_window":{"used_percent":15,"limit_window_seconds":18000}},"limit_name":"`
	var limits []string
	for i := 'a'; i <= 'z'; i++ {
		limits = append(limits, limit+string(i)+`"}`)
	}
	data, err := parseUsage([]byte(`{"rate_limit":{"primary_window":{"used_percent":10,"limit_window_seconds":604800}},"credits":{"balance":"25"},"additional_rate_limits":[`+strings.Join(limits, ",")+`]}`), baseUsage())
	if err != nil || len(data.Buckets) != 12 || data.Buckets[0].ID != "credits" || data.Buckets[11].ID != "weekly" {
		t.Fatalf("%+v %v", data.Buckets, err)
	}
}

func TestWeeklyAndThirtyDaysPreserveWeeklyOnlyHeader(t *testing.T) {
	data, err := parseUsage([]byte(`{"rate_limit":{"primary_window":{"used_percent":18,"limit_window_seconds":604800},"secondary_window":{"used_percent":30,"limit_window_seconds":2592000,"reset_at":1783872000000}}}`), baseUsage())
	if err != nil || data.ShowSecondary || data.Current.Utilization != 18 || data.Weekly.Utilization != 18 || len(data.Buckets) != 2 || data.Buckets[1].ResetsAt != nil {
		t.Fatalf("%+v %v", data, err)
	}
}

func TestParseUsagePopulatesStructuredCreditsDetails(t *testing.T) {
	data, err := parseUsage([]byte(`{
		"rate_limit":{"primary_window":{"used_percent":10,"limit_window_seconds":18000}},
		"credits":{
			"has_credits":true,
			"unlimited":false,
			"overage_limit_reached":true,
			"balance":"56222.0312345678",
			"approx_local_messages":[120,240],
			"approx_cloud_messages":[30,60]
		}
	}`), baseUsage())
	if err != nil {
		t.Fatal(err)
	}
	if data.UsageDetails == nil || data.UsageDetails.Credits == nil {
		t.Fatalf("UsageDetails.Credits = nil")
	}
	c := data.UsageDetails.Credits
	if c.Unit != "credits" || c.Remaining == nil || *c.Remaining < 56222.03 || *c.Remaining > 56222.04 {
		t.Fatalf("Credits = %+v", c)
	}
	if c.Unlimited == nil || *c.Unlimited || c.LimitReached == nil || !*c.LimitReached {
		t.Fatalf("Unlimited/LimitReached = %+v", c)
	}
	if c.DetailText == nil || *c.DetailText != "Limit reached · ~120–240 local msgs · ~30–60 cloud msgs" {
		t.Fatalf("DetailText = %v", c.DetailText)
	}
	if len(data.Buckets) != 2 || data.Buckets[1].ID != "credits" || *data.Buckets[1].StatusText != "56,222.03 credits left" {
		t.Fatalf("Buckets = %+v", data.Buckets)
	}
}

func TestParseUsageHandlesUnlimitedAndKnownZeroCredits(t *testing.T) {
	unlimited, err := parseUsage([]byte(`{"rate_limit":{"primary_window":{"used_percent":5}},"credits":{"has_credits":true,"unlimited":true}}`), baseUsage())
	if err != nil || unlimited.UsageDetails == nil || unlimited.UsageDetails.Credits == nil || !*unlimited.UsageDetails.Credits.Unlimited {
		t.Fatalf("unlimited = %+v err = %v", unlimited, err)
	}
	if len(unlimited.Buckets) != 2 || *unlimited.Buckets[1].StatusText != "Unlimited credits" {
		t.Fatalf("unlimited buckets = %+v", unlimited.Buckets)
	}

	zero, err := parseUsage([]byte(`{"rate_limit":{"primary_window":{"used_percent":5}},"credits":{"has_credits":false,"balance":"0"}}`), baseUsage())
	if err != nil || zero.UsageDetails == nil || zero.UsageDetails.Credits == nil || zero.UsageDetails.Credits.Remaining == nil || *zero.UsageDetails.Credits.Remaining != 0 {
		t.Fatalf("zero = %+v err = %v", zero, err)
	}
	if len(zero.Buckets) != 1 {
		t.Fatalf("zero credits should not emit status bucket: %+v", zero.Buckets)
	}
}
