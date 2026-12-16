package claude

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/AaronFeledy/claude-usage-widget/server/internal/usage"
)

const (
	prepaidFreshTTL = 5 * time.Minute
	prepaidStaleTTL = 15 * time.Minute
)

type prepaidCache struct {
	finances    *usage.FinancialItem
	grants      []usage.CreditGrant
	observedAt  time.Time
	nextAttempt time.Time
	retryDelay  time.Duration
}

type prepaidCreditsResponse struct {
	Amount   *int64  `json:"amount"`
	Currency *string `json:"currency"`
	Balance  *struct {
		Credits *spendAmount `json:"credits"`
		Money   *spendAmount `json:"money"`
	} `json:"balance"`
	AutoReloadSettings *struct {
		Enabled *bool `json:"enabled"`
	} `json:"auto_reload_settings"`
	PromoTranches []prepaidTranche `json:"promo_tranches"`
}

type prepaidTranche struct {
	Name            string `json:"name"`
	Label           string `json:"label"`
	Currency        string `json:"currency"`
	Amount          *int64 `json:"amount"`
	RemainingAmount *int64 `json:"remaining_amount"`
	ExpiresAt       string `json:"expires_at"`
}

func (c *Client) attachPrepaidCredits(ctx context.Context, creds *credentials, data *usage.UsageData, canFetchProfile bool) {
	if data == nil || ctx.Err() != nil {
		return
	}
	// If /api/oauth/usage already carried an authoritative prepaid balance, avoid
	// an extra HTTP round trip.
	if hasPrepaidBalance(data.UsageDetails) {
		return
	}
	if !c.canQueryAuxiliaryAPI() {
		return
	}
	if lockResetMutex(ctx, &c.bankMu) != nil {
		return
	}
	defer c.bankMu.Unlock()
	c.selectBankToken(creds.accessToken)

	now := time.Now()
	orgUUID := orgUUIDFromAccount(c.bank.accountID)
	if orgUUID == "" && canFetchProfile && data.FetchFailure == nil {
		account, err := c.bankAccount(ctx, creds.accessToken)
		var failure *usage.FetchFailure
		if errors.As(err, &failure) {
			data.FetchFailure = failure
		}
		if err == nil {
			orgUUID = orgUUIDFromAccount(account)
		}
	}
	if orgUUID == "" {
		return
	}

	if c.bank.prepaid != nil && now.Sub(c.bank.prepaid.observedAt) <= prepaidFreshTTL {
		applyPrepaidToUsage(data, c.bank.prepaid, usage.DetailOK)
		return
	}
	if data.FetchFailure != nil || now.Before(c.bank.prepaidNext) {
		if c.bank.prepaid != nil && now.Sub(c.bank.prepaid.observedAt) <= prepaidStaleTTL {
			applyPrepaidToUsage(data, c.bank.prepaid, usage.DetailStale)
		}
		return
	}

	endpoint := c.apiBaseURL + "/api/oauth/organizations/" + orgUUID + "/prepaid/credits"
	body, err := c.readBankJSON(ctx, endpoint, creds.accessToken)
	if err != nil {
		var failure *usage.FetchFailure
		var retryAfter time.Time
		if errors.As(err, &failure) {
			failure.Operation = usage.OperationProfile
			retryAfter = failure.RetryAfter
			data.FetchFailure = failure
		}
		c.bank.prepaidDelay = min(5*time.Minute, max(time.Minute, c.bank.prepaidDelay*2))
		c.bank.prepaidNext = time.Now().Add(c.bank.prepaidDelay)
		if retryAfter.After(c.bank.prepaidNext) {
			c.bank.prepaidNext = retryAfter
		}
		if c.bank.prepaid != nil && now.Sub(c.bank.prepaid.observedAt) <= prepaidStaleTTL {
			applyPrepaidToUsage(data, c.bank.prepaid, usage.DetailStale)
		}
		return
	}

	parsed, ok := decodePrepaidCredits(body, time.Now().UTC())
	if !ok {
		c.bank.prepaidDelay = min(5*time.Minute, max(time.Minute, c.bank.prepaidDelay*2))
		c.bank.prepaidNext = time.Now().Add(c.bank.prepaidDelay)
		if c.bank.prepaid != nil && now.Sub(c.bank.prepaid.observedAt) <= prepaidStaleTTL {
			applyPrepaidToUsage(data, c.bank.prepaid, usage.DetailStale)
		}
		return
	}
	c.bank.prepaidDelay = 0
	c.bank.prepaidNext = time.Time{}
	c.bank.prepaid = parsed
	applyPrepaidToUsage(data, parsed, usage.DetailOK)
}

func (c *Client) canQueryAuxiliaryAPI() bool {
	if c.apiBaseURL == "" {
		return false
	}
	if c.apiBaseURL != "https://api.anthropic.com" {
		return true
	}
	return strings.HasPrefix(c.usageURL, "https://api.anthropic.com/")
}

func orgUUIDFromAccount(accountID string) string {
	org, _, ok := strings.Cut(accountID, "/")
	if !ok || !uuidPattern.MatchString(org) {
		return ""
	}
	return org
}

func hasPrepaidBalance(details *usage.UsageDetails) bool {
	if details == nil || details.Finances == nil {
		return false
	}
	for _, item := range details.Finances.Items {
		if item.PrepaidRemainingMinor != nil {
			return true
		}
	}
	return false
}

func decodePrepaidCredits(body []byte, observed time.Time) (*prepaidCache, bool) {
	var resp prepaidCreditsResponse
	if json.Unmarshal(body, &resp) != nil {
		return nil, false
	}
	topCurrency := ""
	if resp.Currency != nil {
		topCurrency = validCurrencyCode(*resp.Currency)
	}
	currency := ""
	var remaining *int64
	if resp.Balance != nil {
		for _, candidate := range []*spendAmount{resp.Balance.Credits, resp.Balance.Money} {
			if candidate == nil {
				continue
			}
			cur := validCurrencyCode(candidate.Currency)
			if cur == "" {
				cur = topCurrency
			}
			if cur == "" && candidate.Minor != nil && *candidate.Minor == 0 {
				cur = "USD"
			}
			if cur != "" && candidate.Exponent == 2 && candidate.Minor != nil && *candidate.Minor >= 0 && *candidate.Minor <= usage.MaxSafeInteger {
				value := *candidate.Minor
				remaining = &value
				currency = cur
				break
			}
		}
	}
	if remaining == nil && resp.Amount != nil && *resp.Amount >= 0 && *resp.Amount <= usage.MaxSafeInteger {
		cur := topCurrency
		if cur == "" && *resp.Amount == 0 {
			cur = "USD"
		}
		if cur != "" {
			value := *resp.Amount
			remaining = &value
			currency = cur
		}
	}

	var autoReload *bool
	if resp.AutoReloadSettings != nil && resp.AutoReloadSettings.Enabled != nil {
		v := *resp.AutoReloadSettings.Enabled
		autoReload = &v
	}

	var grants []usage.CreditGrant
	for _, tranche := range resp.PromoTranches {
		if len(grants) >= usage.MaxDetailItems {
			break
		}
		cur := validCurrencyCode(tranche.Currency)
		if cur == "" {
			cur = currency
		}
		if cur == "" {
			continue
		}
		rem := tranche.RemainingAmount
		if rem == nil {
			rem = tranche.Amount
		}
		if rem == nil || *rem < 0 || *rem > usage.MaxSafeInteger {
			continue
		}
		var total *int64
		if tranche.Amount != nil && *tranche.Amount >= *rem && *tranche.Amount <= usage.MaxSafeInteger {
			v := *tranche.Amount
			total = &v
		}
		remCopy := *rem
		name := cleanPlanName(tranche.Label)
		if name == "" {
			name = cleanPlanName(tranche.Name)
		}
		if name == "" {
			name = "Promo credits"
		}
		var expiresAt *time.Time
		if parsed, err := time.Parse(time.RFC3339, strings.TrimSpace(tranche.ExpiresAt)); err == nil {
			utc := parsed.UTC()
			expiresAt = &utc
		}
		grants = append(grants, usage.CreditGrant{
			DisplayName:    name,
			Currency:       cur,
			RemainingMinor: &remCopy,
			TotalMinor:     total,
			ExpiresAt:      expiresAt,
			Scope:          &usage.UsageScope{Kind: "personal"},
		})
	}

	var finance *usage.FinancialItem
	if remaining != nil || autoReload != nil {
		if currency == "" {
			currency = "USD"
		}
		finance = &usage.FinancialItem{
			Currency:              currency,
			Scope:                 &usage.UsageScope{Kind: "personal"},
			PrepaidRemainingMinor: remaining,
			AutoTopUpEnabled:      autoReload,
		}
	}
	if finance == nil && len(grants) == 0 {
		return nil, false
	}
	return &prepaidCache{finances: finance, grants: grants, observedAt: observed.UTC()}, true
}

func applyPrepaidToUsage(data *usage.UsageData, cached *prepaidCache, state string) {
	if data == nil || cached == nil {
		return
	}
	if data.UsageDetails == nil {
		data.UsageDetails = &usage.UsageDetails{}
	}
	obs := cached.observedAt.UTC()
	if cached.finances != nil {
		item := *cached.finances
		if cached.finances.PrepaidRemainingMinor != nil {
			v := *cached.finances.PrepaidRemainingMinor
			item.PrepaidRemainingMinor = &v
		}
		if cached.finances.AutoTopUpEnabled != nil {
			v := *cached.finances.AutoTopUpEnabled
			item.AutoTopUpEnabled = &v
		}
		if cached.finances.Scope != nil {
			s := *cached.finances.Scope
			item.Scope = &s
		}
		if data.UsageDetails.Finances == nil {
			data.UsageDetails.Finances = &usage.FinancialDetails{
				Observation: usage.Observation{State: state, ObservedAt: &obs},
				Items:       []usage.FinancialItem{item},
			}
		} else {
			merged := false
			for i := range data.UsageDetails.Finances.Items {
				existing := &data.UsageDetails.Finances.Items[i]
				if existing.Currency == item.Currency && existing.PrepaidRemainingMinor == nil {
					existing.PrepaidRemainingMinor = item.PrepaidRemainingMinor
					if existing.AutoTopUpEnabled == nil {
						existing.AutoTopUpEnabled = item.AutoTopUpEnabled
					}
					merged = true
					break
				}
			}
			if !merged {
				data.UsageDetails.Finances.Items = append(data.UsageDetails.Finances.Items, item)
			}
			if state == usage.DetailStale && data.UsageDetails.Finances.State == "" {
				data.UsageDetails.Finances.State = usage.DetailStale
			}
		}
	}
	if len(cached.grants) > 0 && data.UsageDetails.CreditGrants == nil {
		items := make([]usage.CreditGrant, len(cached.grants))
		copy(items, cached.grants)
		data.UsageDetails.CreditGrants = &usage.CreditGrantDetails{
			Observation: usage.Observation{State: state, ObservedAt: &obs},
			Items:       items,
		}
	}
}

func validCurrencyCode(raw string) string {
	code := strings.ToUpper(strings.TrimSpace(raw))
	if len(code) != 3 {
		return ""
	}
	for i := 0; i < 3; i++ {
		if code[i] < 'A' || code[i] > 'Z' {
			return ""
		}
	}
	return code
}
