package antigravity

import (
	"encoding/json"
	"math"
	"regexp"
	"strings"
	"time"

	"github.com/AaronFeledy/claude-usage-widget/server/internal/clirun"
	"github.com/AaronFeledy/claude-usage-widget/server/internal/usage"
)

type envelope struct {
	Status  string `json:"status"`
	Error   string `json:"error"`
	Command *struct {
		Name string `json:"name"`
		Data *struct {
			Groups []group `json:"groups"`
		} `json:"data"`
	} `json:"command"`
}

type group struct {
	Name    string   `json:"name"`
	Buckets []bucket `json:"buckets"`
}

type bucket struct {
	ID                string   `json:"id"`
	Window            string   `json:"window"`
	RemainingFraction *float64 `json:"remaining_fraction"`
	ResetTime         string   `json:"reset_time"`
	Disabled          bool     `json:"disabled"`
}

// windowFamily is a quota window agy reports. Other windows are ignored.
type windowFamily struct {
	window string
	suffix string
	base   string
	label  string
}

var families = []windowFamily{
	{window: "5h", suffix: "-5h", base: usage.BucketSession, label: "5-Hour"},
	{window: "weekly", suffix: "-weekly", base: usage.BucketWeekly, label: "Weekly"},
}

var slugUnsafe = regexp.MustCompile(`[^a-z0-9]+`)

// maxGroupNameRunes bounds a reported group name before it becomes a label.
const maxGroupNameRunes = 60

// decodeEnvelope parses `agy usage --json`. A non-SUCCESS
// status is returned with its error text for phrase matching only.
func decodeEnvelope(body []byte) (envelope, error) {
	var decoded envelope
	if err := json.Unmarshal(body, &decoded); err != nil {
		return envelope{}, errUsageResponse
	}
	return decoded, nil
}

func (e envelope) buckets() ([]usage.Bucket, error) {
	if e.Command == nil || e.Command.Name != "usage" || e.Command.Data == nil {
		return nil, errUsageResponse
	}
	out := []usage.Bucket{}
	for _, group := range e.Command.Data.Groups {
		for _, entry := range group.Buckets {
			if mapped, ok := entry.toBucket(group.Name); ok {
				out = append(out, mapped)
			}
		}
	}
	if len(out) == 0 {
		return nil, errUsageResponse
	}
	return out, nil
}

// toBucket maps one quota. The id without its window suffix names the group:
// gemini is the bare family, 3p is claude_gpt, and anything else is slugged.
func (b bucket) toBucket(groupName string) (usage.Bucket, bool) {
	if b.Disabled || b.RemainingFraction == nil || math.IsNaN(*b.RemainingFraction) || math.IsInf(*b.RemainingFraction, 0) {
		return usage.Bucket{}, false
	}
	for _, family := range families {
		if b.Window != family.window {
			continue
		}
		id, name := family.base, clirun.Printable(groupName, maxGroupNameRunes)
		switch prefix := strings.TrimSuffix(strings.ToLower(b.ID), family.suffix); prefix {
		case "gemini":
			name = "Gemini"
		case "3p":
			id, name = id+"_claude_gpt", "Claude and GPT"
		default:
			slug := strings.Trim(slugUnsafe.ReplaceAllString(prefix, "_"), "_")
			if slug == "" {
				return usage.Bucket{}, false
			}
			id += "_" + slug
		}
		mapped := usage.Bucket{
			ID:          id,
			Label:       strings.TrimSpace(name + " " + family.label),
			Utilization: percentUsed(*b.RemainingFraction),
			Measurement: usage.MeasurementPercent,
		}
		if reset, err := time.Parse(time.RFC3339Nano, b.ResetTime); err == nil && !reset.Equal(time.Unix(0, 0)) {
			utc := reset.UTC()
			mapped.ResetsAt = &utc
		}
		return mapped, true
	}
	return usage.Bucket{}, false
}

// percentUsed converts a remaining fraction to a clamped percent, rounded to
// hundredths so float noise such as 11.399999999999999 never reaches the API.
func percentUsed(remaining float64) float64 {
	return math.Max(0, math.Min(100, math.Round((1-remaining)*10000)/100))
}
