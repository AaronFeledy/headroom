package codex

import (
	"encoding/json"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/AaronFeledy/claude-usage-widget/server/internal/usage"
)

func validWindow(w *whamWindow) bool {
	return w != nil && w.UsedPercent != nil && *w.UsedPercent >= 0 && *w.UsedPercent <= 100
}

func windowBucket(w *whamWindow, id, label string) usage.Bucket {
	value := usageBucket(w)
	b := usage.Bucket{ID: id, Label: label, Utilization: value.Utilization, ResetsAt: value.ResetsAt}
	if b.ResetsAt != nil {
		start := b.ResetsAt.Add(-time.Duration(*w.LimitWindowSeconds) * time.Second)
		b.StartsAt = &start
	}
	return b
}

var decimalBalance = regexp.MustCompile(`^[0-9]+(\.[0-9]+)?$`)
var meterName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9 ._()+-]{0,63}$`)
var separators = regexp.MustCompile(`[^a-z0-9]+`)

func (r whamResponse) optionalMeters(room int) []usage.Bucket {
	var meters []usage.Bucket
	var credits struct {
		Balance    string `json:"balance"`
		HasCredits bool   `json:"has_credits"`
		Unlimited  bool   `json:"unlimited"`
	}
	if json.Unmarshal(r.Credits, &credits) == nil && !credits.Unlimited && len(credits.Balance) <= 32 && decimalBalance.MatchString(credits.Balance) {
		balance, err := strconv.ParseFloat(credits.Balance, 64)
		if err == nil && balance <= float64(usage.MaxSafeInteger) && (credits.HasCredits || balance > 0) {
			text := strconv.FormatFloat(balance, 'f', -1, 64) + " credits left"
			meters = append(meters, usage.Bucket{ID: usage.BucketCredits, Label: "Credits", Measurement: usage.MeasurementStatus, StatusText: &text})
		}
	}

	var limits []json.RawMessage
	_ = json.Unmarshal(r.Additional, &limits)
	seen := map[string]bool{}
	for _, raw := range limits {
		var limit struct {
			Name    string `json:"limit_name"`
			Feature string `json:"metered_feature"`
			Windows struct {
				Primary   *whamWindow `json:"primary_window"`
				Secondary *whamWindow `json:"secondary_window"`
			} `json:"rate_limit"`
		}
		if json.Unmarshal(raw, &limit) != nil {
			continue
		}
		name := strings.TrimSpace(limit.Name)
		if !meterName.MatchString(name) {
			continue
		}
		key := strings.TrimSpace(limit.Feature)
		if key == "" {
			key = name
		}
		if !meterName.MatchString(key) {
			continue
		}
		slug := strings.Trim(separators.ReplaceAllString(strings.ToLower(key), "_"), "_")
		if slug == "" || len(slug) > 48 {
			continue
		}
		for _, w := range []*whamWindow{limit.Windows.Primary, limit.Windows.Secondary} {
			if !validWindow(w) {
				continue
			}
			var id, label string
			switch windowRoleOf(w) {
			case windowRoleSession:
				id, label = "session_", "5-Hour"
			case windowRoleWeekly:
				id, label = "weekly_", "Weekly"
			case windowRoleMonthly:
				id, label = "monthly_", "30-Day"
			default:
				continue
			}
			id += slug
			if seen[id] {
				continue
			}
			seen[id] = true
			meters = append(meters, windowBucket(w, id, name+" "+label))
			if len(meters) >= room {
				return meters
			}
		}
	}
	return meters
}
