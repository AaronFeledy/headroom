package muse

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math"
	"regexp"
	"time"

	"github.com/AaronFeledy/claude-usage-widget/server/internal/clirun"
	"github.com/AaronFeledy/claude-usage-widget/server/internal/usage"
)

const (
	maxEchoedRunes = 200
	microDollars   = 1_000_000
)

var componentLine = regexp.MustCompile(`^[0-9a-f]+:(.*)$`)

type actionReply struct {
	Success      bool          `json:"success"`
	Subscription *subscription `json:"subscription"`
}

type subscription struct {
	Tier *struct {
		Name string `json:"name"`
	} `json:"tier"`
	Usage *struct {
		PercentUsed *float64 `json:"percentUsed"`
		ResetsAt    *float64 `json:"resetsAt"`
	} `json:"usage"`
	// TopupBalance is in micro-dollars.
	TopupBalance       *float64 `json:"topupBalance"`
	TopupRowValueLabel *string  `json:"topupRowValueLabel"`
}

// report is the decoded usage reply: meters, plan name, and optional top-up balance in USD cents.
type report struct {
	buckets    []usage.Bucket
	tier       string
	topupMinor *int64
}

// decodeReport reads the first text/x-component row that carries a
// subscription. Token counts in free text are never parsed.
func decodeReport(body []byte) (report, error) {
	var reply actionReply
	for _, line := range bytes.Split(body, []byte("\n")) {
		match := componentLine.FindSubmatch(bytes.TrimSuffix(line, []byte("\r")))
		var candidate actionReply
		if match != nil && json.Unmarshal(match[1], &candidate) == nil && candidate.Subscription != nil {
			reply = candidate
			break
		}
	}
	plan := reply.Subscription
	if !reply.Success || plan == nil || plan.Usage == nil || plan.Usage.PercentUsed == nil {
		return report{}, errUsageResponse
	}
	weekly := usage.Bucket{
		ID:          usage.BucketWeekly,
		Label:       "Weekly",
		Utilization: math.Max(0, math.Min(100, *plan.Usage.PercentUsed)),
		Measurement: usage.MeasurementPercent,
	}
	if resetsAt := plan.Usage.ResetsAt; resetsAt != nil && *resetsAt > 0 {
		value := time.Unix(int64(*resetsAt), 0).UTC()
		weekly.ResetsAt = &value
	}
	buckets := []usage.Bucket{weekly}
	if plan.TopupBalance != nil && *plan.TopupBalance > 0 {
		text := fmt.Sprintf("$%.2f", *plan.TopupBalance/microDollars)
		if plan.TopupRowValueLabel != nil {
			if label := clirun.Printable(*plan.TopupRowValueLabel, maxEchoedRunes); label != "" {
				text = label
			}
		}
		buckets = append(buckets, usage.Bucket{ID: usage.BucketExtra, Label: "Additional tokens", StatusText: &text, Measurement: usage.MeasurementStatus})
	}
	decoded := report{buckets: buckets}
	if plan.TopupBalance != nil && !math.IsNaN(*plan.TopupBalance) && !math.IsInf(*plan.TopupBalance, 0) && *plan.TopupBalance >= 0 {
		cents := math.Floor(*plan.TopupBalance / (microDollars / 100))
		if cents <= float64(usage.MaxSafeInteger) {
			minor := int64(cents)
			decoded.topupMinor = &minor
		}
	}
	if plan.Tier != nil {
		decoded.tier = clirun.Printable(plan.Tier.Name, maxEchoedRunes)
	}
	return decoded, nil
}
