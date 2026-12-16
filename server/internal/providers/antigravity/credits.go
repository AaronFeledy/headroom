package antigravity

import (
	"context"
	"encoding/json"
	"math"
	"time"

	"github.com/AaronFeledy/claude-usage-widget/server/internal/usage"
)

const (
	creditsTimeout  = 20 * time.Second
	creditsFreshTTL = 10 * time.Minute
	creditsStaleTTL = 30 * time.Minute
)

type creditsCache struct {
	epoch      string
	remaining  *float64
	observedAt time.Time
	next       time.Time
}

type creditsEnvelope struct {
	Status  string `json:"status"`
	Command *struct {
		Name string `json:"name"`
		Data *struct {
			RemainingCredits *float64 `json:"remaining_credits"`
		} `json:"data"`
	} `json:"command"`
}

func decodeCreditsEnvelope(body []byte) (float64, bool) {
	var decoded creditsEnvelope
	if json.Unmarshal(body, &decoded) != nil {
		return 0, false
	}
	if decoded.Status != "SUCCESS" || decoded.Command == nil || decoded.Command.Name != "credits" || decoded.Command.Data == nil {
		return 0, false
	}
	value := decoded.Command.Data.RemainingCredits
	if value == nil || math.IsNaN(*value) || math.IsInf(*value, 0) || *value < 0 || *value > float64(usage.MaxSafeInteger) {
		return 0, false
	}
	return *value, true
}

func (p *Provider) attachCredits(ctx context.Context, binary string, data *usage.UsageData) {
	if data == nil || ctx.Err() != nil {
		return
	}
	epoch := ""
	if data.CredentialEpoch != nil {
		epoch = *data.CredentialEpoch
	}
	now := p.now().UTC()

	p.creditsMu.Lock()
	if p.credits.epoch != epoch {
		p.credits = creditsCache{epoch: epoch}
	}
	cached := p.credits
	p.creditsMu.Unlock()

	if cached.remaining != nil && now.Sub(cached.observedAt) <= creditsFreshTTL {
		applyCredits(data, *cached.remaining, cached.observedAt, usage.DetailOK)
		return
	}
	// The credits run must not eat into the usage run's fetch budget.
	deadline, bounded := ctx.Deadline()
	if now.Before(cached.next) || (bounded && time.Until(deadline) < creditsTimeout) {
		if cached.remaining != nil && now.Sub(cached.observedAt) <= creditsStaleTTL {
			applyCredits(data, *cached.remaining, cached.observedAt, usage.DetailStale)
		}
		return
	}

	output, err := p.runCLI(ctx, binary, []string{"-p", "/credits", "--output-format", "json"}, creditsTimeout)
	var remaining float64
	var ok bool
	if err == nil && output.ExitCode == 0 {
		remaining, ok = decodeCreditsEnvelope(output.Stdout)
	}

	p.creditsMu.Lock()
	if p.credits.epoch == epoch {
		p.credits.next = now.Add(creditsFreshTTL)
		if ok {
			value := remaining
			p.credits.remaining = &value
			p.credits.observedAt = now
		}
		cached = p.credits
	}
	p.creditsMu.Unlock()

	if ok {
		applyCredits(data, remaining, now, usage.DetailOK)
	} else if cached.remaining != nil && now.Sub(cached.observedAt) <= creditsStaleTTL {
		applyCredits(data, *cached.remaining, cached.observedAt, usage.DetailStale)
	}
}

func applyCredits(data *usage.UsageData, remaining float64, observed time.Time, state string) {
	if data.UsageDetails == nil {
		data.UsageDetails = &usage.UsageDetails{}
	}
	obs := observed.UTC()
	label := "AI Credits"
	val := remaining
	unlimited := false
	data.UsageDetails.Credits = &usage.CreditBalanceDetails{
		Observation: usage.Observation{State: state, ObservedAt: &obs},
		Unit:        "ai_credits",
		Label:       &label,
		Remaining:   &val,
		Unlimited:   &unlimited,
	}
}
