package usage

import "context"

type scheduledFetchKey struct{}

// WithScheduledFetch marks a reading eligible for provider-local scheduled retry.
func WithScheduledFetch(ctx context.Context) context.Context {
	return context.WithValue(ctx, scheduledFetchKey{}, true)
}

// IsScheduledFetch distinguishes scheduled readings from explicit refreshes.
func IsScheduledFetch(ctx context.Context) bool {
	marked, _ := ctx.Value(scheduledFetchKey{}).(bool)
	return marked
}
