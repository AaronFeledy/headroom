package codex

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math"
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

type whamCredits struct {
	Balance             string  `json:"balance"`
	HasCredits          bool    `json:"has_credits"`
	Unlimited           bool    `json:"unlimited"`
	OverageLimitReached *bool   `json:"overage_limit_reached"`
	ApproxLocalMessages []int64 `json:"approx_local_messages"`
	ApproxCloudMessages []int64 `json:"approx_cloud_messages"`
}

func (r whamResponse) parseCredits(observed time.Time) (*usage.CreditBalanceDetails, *usage.Bucket) {
	trimmed := bytes.TrimSpace(r.Credits)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return nil, nil
	}
	var credits whamCredits
	if json.Unmarshal(trimmed, &credits) != nil {
		return nil, nil
	}
	var remaining *float64
	hasValidBalance := len(credits.Balance) <= 32 && decimalBalance.MatchString(credits.Balance)
	if hasValidBalance {
		balance, err := strconv.ParseFloat(credits.Balance, 64)
		if err == nil && !math.IsNaN(balance) && !math.IsInf(balance, 0) && balance >= 0 && balance <= float64(usage.MaxSafeInteger) {
			remaining = &balance
		}
	}
	if !credits.Unlimited && remaining == nil {
		return nil, nil
	}
	label := "Credits"
	unlimited := credits.Unlimited
	obs := observed.UTC()
	detailText := formatCreditDetailText(credits)
	details := &usage.CreditBalanceDetails{
		Observation:  usage.Observation{State: usage.DetailOK, ObservedAt: &obs},
		Unit:         "credits",
		Label:        &label,
		Remaining:    remaining,
		Unlimited:    &unlimited,
		LimitReached: credits.OverageLimitReached,
		DetailText:   detailText,
	}
	if credits.Unlimited {
		text := "Unlimited credits"
		return details, &usage.Bucket{
			ID:          usage.BucketCredits,
			Label:       "Credits",
			Measurement: usage.MeasurementStatus,
			StatusText:  &text,
			DetailText:  detailText,
		}
	}
	if credits.HasCredits || (remaining != nil && *remaining > 0) {
		text := formatCreditNumber(*remaining) + " credits left"
		return details, &usage.Bucket{
			ID:          usage.BucketCredits,
			Label:       "Credits",
			Measurement: usage.MeasurementStatus,
			StatusText:  &text,
			DetailText:  detailText,
		}
	}
	return details, nil
}

func formatCreditNumber(value float64) string {
	rounded := math.Round(value*100) / 100
	if rounded == 0 {
		return "0"
	}
	raw := strconv.FormatFloat(rounded, 'f', -1, 64)
	intPart, fracPart, hasFrac := strings.Cut(raw, ".")
	if len(intPart) > 3 {
		var b strings.Builder
		b.Grow(len(intPart) + (len(intPart)-1)/3 + len(fracPart) + 1)
		rem := len(intPart) % 3
		if rem == 0 {
			rem = 3
		}
		b.WriteString(intPart[:rem])
		for i := rem; i < len(intPart); i += 3 {
			b.WriteByte(',')
			b.WriteString(intPart[i : i+3])
		}
		if hasFrac {
			b.WriteByte('.')
			b.WriteString(fracPart)
		}
		return b.String()
	}
	return raw
}

func formatCreditDetailText(credits whamCredits) *string {
	var parts []string
	if credits.OverageLimitReached != nil && *credits.OverageLimitReached {
		parts = append(parts, "Limit reached")
	}
	if r := formatMessageRange(credits.ApproxLocalMessages, "local"); r != "" {
		parts = append(parts, r)
	}
	if r := formatMessageRange(credits.ApproxCloudMessages, "cloud"); r != "" {
		parts = append(parts, r)
	}
	if len(parts) == 0 {
		return nil
	}
	joined := strings.Join(parts, " · ")
	return &joined
}

func formatMessageRange(values []int64, kind string) string {
	if len(values) != 2 {
		return ""
	}
	lo, hi := values[0], values[1]
	if lo < 0 || hi < lo || hi == 0 || hi > usage.MaxSafeInteger {
		return ""
	}
	if lo == hi {
		return fmt.Sprintf("~%s %s msgs", formatCreditNumber(float64(lo)), kind)
	}
	return fmt.Sprintf("~%s–%s %s msgs", formatCreditNumber(float64(lo)), formatCreditNumber(float64(hi)), kind)
}

func (r whamResponse) optionalMeters(room int, creditBucket *usage.Bucket) []usage.Bucket {
	var meters []usage.Bucket
	if creditBucket != nil && room > 0 {
		meters = append(meters, *creditBucket)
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
