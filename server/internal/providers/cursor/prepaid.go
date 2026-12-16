package cursor

import (
	"context"
	"encoding/json"
	"time"
)

const prepaidBillingPath = "/api/dashboard/get-user-prepaid-billing"

type prepaidBillingWire struct {
	AvailableCents exactMinor `json:"availableCents"`
	AutoTopUp      *struct {
		Enabled *bool `json:"enabled"`
	} `json:"autoTopUp"`
}

type prepaidObservation struct {
	available *int64
	autoTopUp *bool
	observed  time.Time
	stale     bool
}

func parsePrepaidBilling(body []byte) *prepaidObservation {
	var wire prepaidBillingWire
	if json.Unmarshal(body, &wire) != nil || wire.AvailableCents.invalid {
		return nil
	}
	var autoTopUp *bool
	if wire.AutoTopUp != nil && wire.AutoTopUp.Enabled != nil {
		v := *wire.AutoTopUp.Enabled
		autoTopUp = &v
	}
	if wire.AvailableCents.value == nil && autoTopUp == nil {
		return nil
	}
	return &prepaidObservation{
		available: wire.AvailableCents.value,
		autoTopUp: autoTopUp,
	}
}

func (c *Client) fetchPrepaidBilling(ctx context.Context, cookie string) *prepaidObservation {
	entry := c.optionalRead(ctx, cookie, prepaidBillingPath)
	parsed := parsePrepaidBilling(entry.body)
	if parsed == nil {
		return nil
	}
	parsed.observed = entry.observed
	parsed.stale = c.discovery.Now().Sub(entry.observed) >= 5*time.Minute
	return parsed
}
