package claude

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"strings"
	"time"

	"github.com/AaronFeledy/claude-usage-widget/server/internal/usage"
)

type usageResponse struct {
	Spend             json.RawMessage      `json:"spend"`
	FiveHour          *usageBucketResponse `json:"five_hour"`
	SevenDay          *usageBucketResponse `json:"seven_day"`
	SevenDayOAuthApps *usageBucketResponse `json:"seven_day_oauth_apps"`
	SevenDaySonnet    *usageBucketResponse `json:"seven_day_sonnet"`
	SevenDayOpus      *usageBucketResponse `json:"seven_day_opus"`
	Limits            []limitEntry         `json:"limits"`
	ExtraUsage        *extraUsageResponse  `json:"extra_usage"`
}

type usageBucketResponse struct {
	Utilization *float64 `json:"utilization"`
	ResetsAt    string   `json:"resets_at"`
}

type limitEntry struct {
	Kind     string     `json:"kind"`
	Percent  *float64   `json:"percent"`
	ResetsAt string     `json:"resets_at"`
	IsActive *bool      `json:"is_active"`
	Scope    limitScope `json:"scope"`
}

type limitScope struct {
	Model limitModel `json:"model"`
}

type limitModel struct {
	DisplayName string `json:"display_name"`
}

type statusError struct {
	failure    *usage.FetchFailure
	statusCode int
	body       string
}

func (e statusError) message() string {
	if e.statusCode == http.StatusTooManyRequests {
		return "Rate limited. Will retry."
	}
	return fmt.Sprintf("API error (%d)", e.statusCode)
}

func parseUsageResponse(body []byte, subscription *string) (usage.UsageData, error) {
	var response usageResponse
	if err := json.Unmarshal(body, &response); err != nil {
		return usage.UsageData{}, fmt.Errorf("parse usage response: %w", err)
	}

	var session usage.Bucket
	var weekly usage.Bucket
	sessionFound := false
	weeklyFound := false
	sessionActive := false
	sessionFromFiveHour := false
	weeklyActive := false
	scoped := make([]usage.Bucket, 0, len(response.Limits))
	for index, limit := range response.Limits {
		active := limit.IsActive == nil || *limit.IsActive
		window := usageBucketResponse{Utilization: limit.Percent, ResetsAt: limit.ResetsAt}
		switch limit.Kind {
		case "session":
			if limit.Percent == nil || sessionFound && (sessionActive || !active) {
				continue
			}
			bucket, err := window.toBucket("session", primaryLabel)
			if err != nil {
				return usage.UsageData{}, fmt.Errorf("limits[%d] session: %w", index, err)
			}
			session = bucket
			sessionFound = true
			sessionActive = active
			sessionFromFiveHour = true
		case "weekly_all":
			if limit.Percent == nil || weeklyFound && (weeklyActive || !active) {
				continue
			}
			bucket, err := window.toBucket("weekly", secondaryLabel)
			if err != nil {
				return usage.UsageData{}, fmt.Errorf("limits[%d] weekly_all: %w", index, err)
			}
			weekly = bucket
			weeklyFound = true
			weeklyActive = active
		case "weekly_scoped":
			if strings.TrimSpace(limit.Scope.Model.DisplayName) == "" || limit.Percent == nil {
				continue
			}
			bucket, err := window.toBucket("weekly_"+slugify(limit.Scope.Model.DisplayName), limit.Scope.Model.DisplayName)
			if err != nil {
				return usage.UsageData{}, fmt.Errorf("limits[%d] weekly_scoped: %w", index, err)
			}
			scoped = append(scoped, bucket)
		default:
			continue
		}
	}

	if !sessionFound && response.FiveHour != nil && response.FiveHour.Utilization != nil {
		bucket, err := response.FiveHour.toBucket("session", primaryLabel)
		if err != nil {
			return usage.UsageData{}, fmt.Errorf("five_hour: %w", err)
		}
		session = bucket
		sessionFound = true
		sessionFromFiveHour = true
	}
	if !weeklyFound {
		for _, window := range []*usageBucketResponse{response.SevenDay, response.SevenDayOAuthApps} {
			if window == nil || window.Utilization == nil {
				continue
			}
			bucket, err := window.toBucket("weekly", secondaryLabel)
			if err != nil {
				return usage.UsageData{}, fmt.Errorf("weekly: %w", err)
			}
			weekly = bucket
			weeklyFound = true
			break
		}
	}

	buckets := make([]usage.Bucket, 0, 2+len(scoped)+2)
	if sessionFound {
		buckets = append(buckets, session)
	}
	if weeklyFound {
		buckets = append(buckets, weekly)
	}
	buckets = append(buckets, scoped...)
	legacy := []struct {
		id     string
		label  string
		window *usageBucketResponse
	}{
		{id: "weekly_sonnet", label: "Sonnet", window: response.SevenDaySonnet},
		{id: "weekly_opus", label: "Opus", window: response.SevenDayOpus},
	}
	for _, candidate := range legacy {
		if candidate.window == nil || candidate.window.Utilization == nil || containsBucket(buckets, candidate.id) {
			continue
		}
		bucket, err := candidate.window.toBucket(candidate.id, candidate.label)
		if err != nil {
			return usage.UsageData{}, fmt.Errorf("%s: %w", candidate.id, err)
		}
		buckets = append(buckets, bucket)
	}

	base := usage.UsageData{ProviderName: providerName, Subtitle: subscription, SessionFromFiveHour: sessionFromFiveHour}
	spendDetails := response.extraSpend()
	if spendDetails != nil {
		base.UsageDetails = &usage.UsageDetails{Finances: spendDetails}
	}
	if extra, ok := response.ExtraUsage.toBucket(); ok {
		if spendDetails != nil && len(spendDetails.Items) > 0 && spendDetails.Items[0].ExtraUsedMinor != nil {
			item := spendDetails.Items[0]
			status := usd(*item.ExtraUsedMinor) + " used"
			if item.ExtraCapMinor != nil {
				status = usd(*item.ExtraUsedMinor) + " / " + usd(*item.ExtraCapMinor)
			}
			extra.StatusText = &status
		}
		buckets = append(buckets, extra)
	}
	if len(buckets) == 0 {
		return usage.UsageData{}, fmt.Errorf("no usage windows in response")
	}

	attachPlan(&base)
	return base.WithBuckets(buckets), nil
}

func containsBucket(buckets []usage.Bucket, id string) bool {
	for _, bucket := range buckets {
		if bucket.ID == id {
			return true
		}
	}
	return false
}

func slugify(value string) string {
	var slug strings.Builder
	separatorPending := false
	for _, character := range strings.ToLower(value) {
		if character >= 'a' && character <= 'z' || character >= '0' && character <= '9' {
			if separatorPending && slug.Len() > 0 {
				slug.WriteByte('_')
			}
			slug.WriteRune(character)
			separatorPending = false
			continue
		}
		separatorPending = slug.Len() > 0
	}
	if slug.Len() == 0 {
		return "model"
	}
	return slug.String()
}

func (b usageBucketResponse) toBucket(id string, label string) (usage.Bucket, error) {
	bucket, err := b.toUsageBucket()
	if err != nil {
		return usage.Bucket{}, err
	}
	return usage.Bucket{ID: id, Label: label, Utilization: bucket.Utilization, ResetsAt: bucket.ResetsAt}, nil
}

func (b usageBucketResponse) toUsageBucket() (usage.UsageBucket, error) {
	var reset *time.Time
	if strings.TrimSpace(b.ResetsAt) != "" {
		parsed, err := time.Parse(time.RFC3339, b.ResetsAt)
		if err != nil {
			return usage.UsageBucket{}, fmt.Errorf("resets_at: %w", err)
		}
		utc := parsed.UTC()
		reset = &utc
	}
	return usage.UsageBucket{Utilization: math.Min(math.Max(*b.Utilization, 0), 100), ResetsAt: reset}, nil
}

func formatCredentialError(err error, goos string) string {
	if err == nil {
		return ""
	}
	if errors.Is(err, ErrCredentialsMissing) {
		return "Not signed in."
	}
	if errors.Is(err, ErrKeychainLocked) {
		return "The macOS Keychain is locked. Unlock it so Headroom can read your Claude Code sign-in."
	}
	if errors.Is(err, ErrKeychainUnavailable) {
		return "Headroom couldn't read your Claude Code sign-in from the macOS Keychain."
	}
	return "Saved sign-in could not be read. Sign in again."
}

func formatFetchError(err error) string {
	if err == nil {
		return ""
	}
	if usage.IsTimeout(err) {
		return "Request timed out"
	}
	if errors.Is(err, context.Canceled) {
		return "Request canceled"
	}
	return "Usage request failed. Will retry."
}
