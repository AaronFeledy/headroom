package cli

import (
	"context"
	"errors"
	"strings"
	"testing"
)

const guardBody = `[{"provider_name":"Codex","is_success":true,"error":null,"needs_reauth":false,"fetch_status":{"fetched_at":"2026-09-11T11:55:00Z"},"buckets":[{"id":"weekly","label":"Weekly","utilization":80,"measurement":"percent","resets_at":"2026-09-12T00:00:00Z"}]}]`

func TestGuard(t *testing.T) {
	for _, tc := range []struct {
		name, args, from, to string
		want                 error
	}{
		{"equal", "chatgpt weekly 20", "", "", nil},
		{"decimal equality", "chatgpt weekly 99.9", "80", "0.1", nil},
		{"low", "codex weekly 21", "", "", ErrQuotaLow},
		{"other account", "claude:work weekly 20", `"Codex"`, `"Claude (Work)","account":{"id":"work","label":"Work"},"provider_type":"Claude"`, nil},
		{"unknown provider", "claude weekly 20", "", "", ErrQuotaUnknown},
		{"unknown meter", "codex session 20", "", "", ErrQuotaUnknown},
		{"too old", "--max-age 4m codex weekly 1", "", "", ErrQuotaUnknown},
		{"missing timestamp", "codex weekly 0", "fetched_at", "other", ErrQuotaUnknown},
		{"expired", "codex weekly 0", "09-12", "09-10", ErrQuotaUnknown},
		{"status only", "codex weekly 0", "percent", "status", ErrQuotaUnknown},
		{"absent", "codex weekly 0", `"error":null`, `"account_presence":"absent","error":null`, ErrQuotaUnknown},
		{"failed", "codex weekly 0", `"is_success":true,"error":null`, `"is_success":false,"error":"failed"`, ErrQuotaUnknown},
	} {
		t.Run(tc.name, func(t *testing.T) {
			body := []byte(strings.Replace(guardBody, tc.from, tc.to, 1))
			opts, _, _ := baseOptions(body)
			opts.Args = strings.Fields("guard " + tc.args)
			calls := 0
			opts.FetchLocal = func(ctx context.Context) (LocalSnapshot, error) {
				calls++
				if strings.Contains(string(DesktopUsageRequest(ctx)), "look") {
					t.Fatal("guard sent a look")
				}
				return LocalSnapshot{Body: body, Status: "ready"}, nil
			}
			if err := Run(t.Context(), opts); !errors.Is(err, tc.want) || calls != 1 {
				t.Fatalf("got %v, calls %d", err, calls)
			}
		})
	}
}

func TestGuardRejectsEmptyTransport(t *testing.T) {
	for _, flag := range []string{"--url=", "--ssh="} {
		opts, _, _ := baseOptions([]byte(guardBody))
		opts.Args = []string{"guard", flag, "codex", "weekly", "10"}
		opts.FetchLocal = func(context.Context) (LocalSnapshot, error) {
			t.Fatal("empty transport fell through to the desktop")
			return LocalSnapshot{}, nil
		}
		if err := Run(t.Context(), opts); err == nil || errors.Is(err, ErrQuotaUnknown) {
			t.Fatal(err)
		}
	}
}

func TestGuardOfflineAndBadThreshold(t *testing.T) {
	opts, _, _ := baseOptions([]byte(guardBody))
	opts.FetchLocal = func(context.Context) (LocalSnapshot, error) {
		return LocalSnapshot{Body: []byte(guardBody), Status: "offline"}, nil
	}
	opts.Args = strings.Fields("guard codex weekly 10")
	if err := Run(t.Context(), opts); !errors.Is(err, ErrQuotaUnknown) {
		t.Fatal(err)
	}
	opts.Args[3] = "NaN"
	if err := Run(t.Context(), opts); err == nil || errors.Is(err, ErrQuotaUnknown) {
		t.Fatal(err)
	}
}
