package claude

import (
	"encoding/json"
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"

	"github.com/AaronFeledy/claude-usage-widget/server/internal/usage"
)

type extraUsageResponse struct {
	IsEnabled    *bool    `json:"is_enabled"`
	MonthlyLimit *float64 `json:"monthly_limit"`
	UsedCredits  *float64 `json:"used_credits"`
	Utilization  *float64 `json:"utilization"`
}

func (e *extraUsageResponse) toBucket() (usage.Bucket, bool) {
	if e == nil {
		return usage.Bucket{}, false
	}
	enabled := e.IsEnabled != nil && *e.IsEnabled
	used := floatOrZero(e.UsedCredits)
	limit := floatOrZero(e.MonthlyLimit)
	if !usage.ShouldShowCreditMeter(enabled, used, e.Utilization) {
		return usage.Bucket{}, false
	}
	util := usage.CreditUtilization(used, limit, e.Utilization)
	status := formatExtraUsageStatus(used, limit)
	measurement := ""
	if e.Utilization == nil && limit <= 0 {
		measurement = usage.MeasurementStatus
	}
	return usage.Bucket{
		Measurement: measurement,
		ID:          usage.BucketExtra,
		Label:       "Extra usage",
		Utilization: util,
		StatusText:  &status,
	}, true
}

func floatOrZero(value *float64) float64 {
	if value == nil {
		return 0
	}
	return *value
}

func formatExtraUsageStatus(used, limit float64) string {
	if limit > 0 {
		return fmt.Sprintf("%s / %s credits", formatCredits(used), formatCredits(limit))
	}
	if used > 0 {
		return fmt.Sprintf("%s credits used", formatCredits(used))
	}
	return "Extra usage enabled"
}

func formatCredits(value float64) string {
	if math.Abs(value-math.Round(value)) < 1e-9 {
		return strconv.FormatInt(int64(math.Round(value)), 10)
	}
	formatted := strconv.FormatFloat(value, 'f', 2, 64)
	return strings.TrimRight(strings.TrimRight(formatted, "0"), ".")
}

func attachPlan(data *usage.UsageData) {
	if data.Subtitle == nil {
		return
	}
	label := cleanPlanName(*data.Subtitle)
	if label == "" {
		return
	}
	if data.UsageDetails == nil {
		data.UsageDetails = &usage.UsageDetails{}
	}
	data.UsageDetails.Plan = &usage.PlanDetails{Observation: usage.Observation{State: usage.DetailOK}, Label: &label}
}

type spendAmount struct {
	Currency string `json:"currency"`
	Exponent int    `json:"exponent"`
	Minor    *int64 `json:"amount_minor"`
}

func (a spendAmount) matches(value *float64) bool {
	return a.Currency == "USD" && a.Exponent == 2 && a.Minor != nil && *a.Minor >= 0 && *a.Minor <= usage.MaxSafeInteger &&
		value != nil && *value == float64(*a.Minor)
}

// The legacy credit fields alone do not establish a currency or scale.
func (r usageResponse) extraSpend() *usage.FinancialDetails {
	var spend struct {
		Used  spendAmount `json:"used"`
		Limit spendAmount `json:"limit"`
	}
	extra := r.ExtraUsage
	if extra == nil || json.Unmarshal(r.Spend, &spend) != nil || !spend.Used.matches(extra.UsedCredits) {
		return nil
	}
	if _, show := extra.toBucket(); !show {
		return nil
	}
	item := usage.FinancialItem{Currency: "USD", ExtraUsedMinor: spend.Used.Minor, ExtraEnabled: extra.IsEnabled}
	if spend.Limit.matches(extra.MonthlyLimit) {
		item.ExtraCapMinor = spend.Limit.Minor
	}
	now := time.Now().UTC()
	return &usage.FinancialDetails{Observation: usage.Observation{State: usage.DetailOK, ObservedAt: &now}, Items: []usage.FinancialItem{item}}
}

func usd(minor int64) string { return fmt.Sprintf("$%d.%02d", minor/100, minor%100) }
