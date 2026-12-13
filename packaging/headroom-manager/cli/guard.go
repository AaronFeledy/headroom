package cli

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"
)

var (
	ErrQuotaLow     = errors.New("remaining quota below threshold")
	ErrQuotaUnknown = errors.New("quota unknown or stale")
)

func runGuard(ctx context.Context, options Options, args []string) error {
	set := flag.NewFlagSet("guard", flag.ContinueOnError)
	set.SetOutput(options.Stderr)
	var flags dashboardFlags
	set.StringVar(&flags.url, "url", "", "HTTP(S) server base URL")
	set.StringVar(&flags.ssh, "ssh", "", "SSH destination ([user@]host[:port])")
	age := set.Duration("max-age", 15*time.Minute, "maximum age of a successful reading")
	set.Usage = func() {
		fmt.Fprintln(options.Stderr, "Usage: headroom guard [options] PROVIDER METER MIN_LEFT")
		fmt.Fprintln(options.Stderr, "Example: headroom guard chatgpt weekly 20")
		fmt.Fprintln(options.Stderr, "Exit 0 for enough quota, 4 for below minimum, 3 for unknown or stale.")
		set.PrintDefaults()
	}
	if err := set.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	emptyTransport := false
	set.Visit(func(f *flag.Flag) {
		if (f.Name == "url" || f.Name == "ssh") && strings.TrimSpace(f.Value.String()) == "" {
			emptyTransport = true
		}
	})
	if emptyTransport || set.NArg() != 3 || set.Arg(0) == "" || set.Arg(1) == "" || *age <= 0 || (flags.ssh != "" && flags.url != "") {
		return errors.New("usage: headroom guard [--max-age DURATION] [--url URL | --ssh HOST] PROVIDER METER MIN_LEFT")
	}
	minimum, err := strconv.ParseFloat(set.Arg(2), 64)
	if err != nil || math.IsNaN(minimum) || minimum < 0 || minimum > 100 {
		return errors.New("MIN_LEFT must be a percentage from 0 to 100")
	}
	row := set.Arg(0)
	if strings.EqualFold(row, "ChatGPT") {
		row = "Codex"
	}
	snapshot, providers, err := fetchUsage(ctx, options, flags)
	if err != nil {
		var invalid connectionInputError
		if errors.As(err, &invalid) {
			return err
		}
		return fmt.Errorf("%w: %w", ErrQuotaUnknown, err)
	}
	if snapshot.Status != "" && snapshot.Status != "ready" {
		return ErrQuotaUnknown
	}
	now := options.Now()
	var match *Provider
	for i := range providers {
		provider := &providers[i]
		key := provider.ProviderName
		if provider.Account != nil {
			key = provider.Type() + ":" + provider.Account.ID
		}
		if strings.EqualFold(row, key) {
			if match != nil {
				return ErrQuotaUnknown
			}
			match = provider
		}
	}
	if match == nil || !match.IsSuccess || match.AccountAbsent || match.NeedsReauth ||
		match.fetchedAt.IsZero() || now.Sub(match.fetchedAt) > *age || match.fetchedAt.After(now.Add(time.Minute)) {
		return ErrQuotaUnknown
	}
	for _, b := range match.Buckets {
		if b.ID != set.Arg(1) {
			continue
		}
		if statusOnly(b) || b.ResetsAt != nil && !b.ResetsAt.After(now) || b.StartsAt != nil && b.StartsAt.After(now) {
			return ErrQuotaUnknown
		}
		if b.Utilization+minimum > 100 {
			return ErrQuotaLow
		}
		return nil
	}
	return ErrQuotaUnknown
}
