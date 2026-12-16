package antigravity

import (
	"context"
	"os/exec"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"github.com/AaronFeledy/claude-usage-widget/server/internal/clirun"
	"github.com/AaronFeledy/claude-usage-widget/server/internal/usage"
	"github.com/AaronFeledy/claude-usage-widget/server/internal/winprofile"
	"github.com/AaronFeledy/claude-usage-widget/server/providercli"
)

const sampleCredits = `{"conversation_id":"","status":"SUCCESS","command":{"name":"credits","data":{"remaining_credits":2500,"upgrade_uri":"https://antigravity.google/g1-upgrade"}}}`

func TestFetchAttachesCreditsAndCachesBetweenPolls(t *testing.T) {
	fixture := newAGYFixture(t)
	fixture.installOwn(t)
	var creditRuns atomic.Int32
	now := time.Date(2026, 10, 21, 12, 0, 0, 0, time.UTC)
	failCredits := false
	provider := NewProvider(Options{
		Environment: winprofile.Environment{GOOS: "linux", Home: fixture.home, Env: noEnv},
		Search: providercli.Search{
			Candidates: []string{fixture.own},
			LookPath:   func(string) (string, error) { return "", exec.ErrNotFound },
			Platform:   &testPlatform,
		},
		Now: func() time.Time { return now },
		Run: func(_ context.Context, cmd clirun.Command) (clirun.Result, error) {
			if slices.Equal(cmd.Args, []string{"usage", "--json"}) {
				return clirun.Result{Stdout: []byte(sampleUsage)}, nil
			}
			if slices.Equal(cmd.Args, []string{"-p", "/credits", "--output-format", "json"}) {
				creditRuns.Add(1)
				if failCredits {
					return clirun.Result{ExitCode: 2, Stderr: []byte("API key not supported")}, nil
				}
				return clirun.Result{Stdout: []byte(sampleCredits)}, nil
			}
			t.Fatalf("unexpected args: %v", cmd.Args)
			return clirun.Result{}, nil
		},
	})

	first := fetch(t, provider)
	if first.Error != nil || first.UsageDetails == nil || first.UsageDetails.Credits == nil {
		t.Fatalf("credits missing: %+v err=%v", first.UsageDetails, first.Error)
	}
	c := first.UsageDetails.Credits
	if c.State != usage.DetailOK || c.Unit != "ai_credits" || c.Remaining == nil || *c.Remaining != 2500 {
		t.Fatalf("credits = %+v", c)
	}

	// Within 10m TTL, credits are cached without starting agy a second time for credits.
	now = now.Add(5 * time.Minute)
	second := fetch(t, provider)
	if creditRuns.Load() != 1 || second.UsageDetails.Credits == nil || *second.UsageDetails.Credits.Remaining != 2500 {
		t.Fatalf("creditRuns = %d, credits = %+v", creditRuns.Load(), second.UsageDetails.Credits)
	}

	// After 10m TTL, a failed /credits command keeps stale value without failing usage.
	failCredits = true
	now = now.Add(10 * time.Minute)
	third := fetch(t, provider)
	if third.Error != nil || third.Auth.State != "signed_in" || third.UsageDetails.Credits == nil || third.UsageDetails.Credits.State != usage.DetailStale {
		t.Fatalf("stale credits failed: err=%v auth=%+v credits=%+v", third.Error, third.Auth, third.UsageDetails.Credits)
	}
}

func TestFetchSkipsCreditsWhenFetchBudgetIsShort(t *testing.T) {
	fixture := newAGYFixture(t)
	fixture.installOwn(t)
	var creditRuns atomic.Int32
	provider := NewProvider(Options{
		Environment: winprofile.Environment{GOOS: "linux", Home: fixture.home, Env: noEnv},
		Search: providercli.Search{
			Candidates: []string{fixture.own},
			LookPath:   func(string) (string, error) { return "", exec.ErrNotFound },
			Platform:   &testPlatform,
		},
		Run: func(_ context.Context, cmd clirun.Command) (clirun.Result, error) {
			if !slices.Equal(cmd.Args, []string{"usage", "--json"}) {
				creditRuns.Add(1)
			}
			return clirun.Result{Stdout: []byte(sampleUsage)}, nil
		},
	})
	ctx, cancel := context.WithTimeout(context.Background(), creditsTimeout/2)
	defer cancel()

	data, err := provider.Fetch(ctx)

	if err != nil || data.Error != nil || creditRuns.Load() != 0 {
		t.Fatalf("err=%v data.Error=%v creditRuns=%d", err, data.Error, creditRuns.Load())
	}
}

func TestDecodeCreditsEnvelopeValidatesBounds(t *testing.T) {
	if got, ok := decodeCreditsEnvelope([]byte(`{"status":"SUCCESS","command":{"name":"credits","data":{"remaining_credits":0}}}`)); !ok || got != 0 {
		t.Fatalf("zero = (%v, %v), want (0, true)", got, ok)
	}
	for _, bad := range []string{
		`{"status":"ERROR","command":{"name":"credits","data":{"remaining_credits":10}}}`,
		`{"status":"SUCCESS","command":{"name":"usage","data":{"remaining_credits":10}}}`,
		`{"status":"SUCCESS","command":{"name":"credits","data":{"remaining_credits":-1}}}`,
		`{"status":"SUCCESS","command":{"name":"credits","data":{}}}`,
	} {
		if got, ok := decodeCreditsEnvelope([]byte(bad)); ok {
			t.Fatalf("accepted invalid %s as %v", bad, got)
		}
	}
}
