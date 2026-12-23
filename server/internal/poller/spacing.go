package poller

import (
	"net/http"
	"time"

	"github.com/AaronFeledy/claude-usage-widget/server/internal/usage"
)

// cleanStreakToStepDown is the number of consecutive successful usage
// responses that earns one spacing reduction.
const (
	cleanStreakToStepDown = 4
	maxAuthBackoff        = 15 * time.Minute
)

// authBackoffDelay doubles base for each consecutive upstream HTTP auth failure
// past the first, capped at capDelay so short intervals still reach the cap.
func authBackoffDelay(base, capDelay time.Duration, streak int) time.Duration {
	if streak < 2 {
		return 0
	}
	if base <= 0 {
		base = time.Minute
	}
	if capDelay < base {
		capDelay = base
	}
	delay := base
	for step := 1; step < streak && delay < capDelay; step++ {
		delay = min(capDelay, delay*2)
	}
	return delay
}

func providerPolicy(provider usage.Provider) usage.PollPolicy {
	policied, ok := provider.(usage.PollPolicyProvider)
	if !ok {
		return usage.PollPolicy{}
	}
	policy := policied.PollPolicy()
	if policy.ScheduledMin <= 0 || policy.ScheduledMax < policy.ScheduledMin {
		policy.ScheduledMin, policy.ScheduledMax = 0, 0
	}
	if policy.MinSpacing <= 0 && policy.ScheduledMin == 0 && !policy.ReadsOnLook {
		return usage.PollPolicy{}
	}
	policy.MinSpacing = max(0, policy.MinSpacing)
	if policy.MaxSpacing < policy.MinSpacing {
		policy.MaxSpacing = policy.MinSpacing
	}
	if policy.IdleSpacing < 0 {
		policy.IdleSpacing = 0
	}
	return policy
}

func (s *providerState) hasPolicy() bool { return s.policy.MinSpacing > 0 }

// scheduledDelay raises the configured or drawn base to the provider's
// learned spacing and idle delay.
func (s *providerState) scheduledDelay() time.Duration {
	base := s.interval
	low, high := s.policy.ScheduledMin, s.policy.ScheduledMax
	if low > 0 && base <= high {
		base = low
		if low < high {
			base = s.owner.drawDelay(low, high)
		}
	}
	return max(base, s.spacing, s.idle)
}

// insideSpacingWindow reports whether the last attempt that reached the
// source is still younger than the provider's learned spacing.
func (s *providerState) insideSpacingWindow(now time.Time) bool {
	return s.spacing > 0 && !s.responseAt.IsZero() && now.Before(s.responseAt.Add(s.spacing))
}

// learnSpacing adapts the next spacing after an attempt: a usage 429 doubles
// it, and four clean usage responses step it back toward the minimum.
func (s *providerState) learnSpacing(success bool, failure *usage.FetchFailure) {
	if !s.hasPolicy() {
		return
	}
	if usageRateLimited(failure) {
		s.spacing = min(s.policy.MaxSpacing, s.spacing*2)
		s.cleanStreak = 0
		return
	}
	if !success {
		return
	}
	s.cleanStreak++
	if s.cleanStreak < cleanStreakToStepDown {
		return
	}
	s.cleanStreak = 0
	if s.spacing > s.policy.MinSpacing {
		s.spacing = max(s.policy.MinSpacing, s.spacing*3/4)
	}
}

// usageRateLimited distinguishes the usage operation from auxiliary requests
// that share the provider's cooldown but not its spacing budget.
func usageRateLimited(failure *usage.FetchFailure) bool {
	return failure != nil &&
		failure.Kind == usage.FailureRateLimited &&
		failure.Operation == usage.OperationUsage &&
		failure.HTTPStatus == http.StatusTooManyRequests
}
