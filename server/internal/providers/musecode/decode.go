package musecode

import (
	"encoding/json"
	"math"
	"time"

	"github.com/AaronFeledy/claude-usage-widget/server/internal/clirun"
	"github.com/AaronFeledy/claude-usage-widget/server/internal/usage"
)

const maxEchoedRunes = 200

type usageReport struct {
	SchemaVersion int        `json:"schemaVersion"`
	Allowance     *allowance `json:"allowance"`
	Reason        *string    `json:"reason"`
}

type allowance struct {
	Tier   string  `json:"tier"`
	Weekly *window `json:"weekly"`
	Window *window `json:"window"`
}

type window struct {
	ResetsAtMs  *int64   `json:"resetsAtMs"`
	UsedPercent *float64 `json:"usedPercent"`
}

// report is the decoded `muse usage --json` output: meters with the plan
// name, or the reason Meta sent no allowance.
type report struct {
	buckets []usage.Bucket
	tier    string
	reason  string
}

func decodeReport(body []byte) (report, error) {
	var decoded usageReport
	if err := json.Unmarshal(body, &decoded); err != nil || decoded.SchemaVersion != 1 {
		return report{}, errUsageResponse
	}
	if decoded.Allowance == nil {
		if decoded.Reason == nil || *decoded.Reason == "" {
			return report{}, errUsageResponse
		}
		return report{reason: *decoded.Reason}, nil
	}
	buckets := make([]usage.Bucket, 0, 2)
	// Meta omits window while the 5-hour window is idle; the session meter is
	// left out rather than reported as zero.
	for _, entry := range []struct {
		value *window
		id    string
		label string
	}{
		{decoded.Allowance.Window, usage.BucketSession, "5-Hour"},
		{decoded.Allowance.Weekly, usage.BucketWeekly, "Weekly"},
	} {
		if bucket, ok := windowBucket(entry.value, entry.id, entry.label); ok {
			buckets = append(buckets, bucket)
		}
	}
	if len(buckets) == 0 {
		return report{}, errUsageResponse
	}
	return report{buckets: buckets, tier: clirun.Printable(decoded.Allowance.Tier, maxEchoedRunes)}, nil
}

// windowBucket clamps usedPercent, which is already a percent and may exceed
// 100, without scaling it.
func windowBucket(value *window, id string, label string) (usage.Bucket, bool) {
	if value == nil || value.UsedPercent == nil || math.IsNaN(*value.UsedPercent) || math.IsInf(*value.UsedPercent, 0) {
		return usage.Bucket{}, false
	}
	bucket := usage.Bucket{
		ID:          id,
		Label:       label,
		Utilization: math.Max(0, math.Min(100, *value.UsedPercent)),
		Measurement: usage.MeasurementPercent,
	}
	if value.ResetsAtMs != nil && *value.ResetsAtMs > 0 {
		reset := time.UnixMilli(*value.ResetsAtMs).UTC()
		bucket.ResetsAt = &reset
	}
	return bucket, true
}
