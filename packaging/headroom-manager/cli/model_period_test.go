package cli

import (
	"math"
	"strings"
	"testing"
	"time"
)

func TestPacingUsesReportedPeriod(t *testing.T) {
	now := time.Date(2026, 2, 15, 0, 0, 0, 0, time.UTC)
	for _, provider := range []string{"Cursor", "FutureProvider"} {
		body := `[{"provider_name":"PROVIDER","error":null,"is_success":true,"needs_reauth":false,"buckets":[{"id":"plan","label":"Plan","utilization":50,"starts_at":"2026-02-01T00:00:00Z","resets_at":"2026-03-01T00:00:00Z"}]}]`
		providers, err := decodeUsage([]byte(strings.Replace(body, "PROVIDER", provider, 1)))
		if err != nil {
			t.Fatal(err)
		}
		got := pacing(provider, providers[0].Buckets[0], now)
		if !got.available || math.Abs(got.expected-50) > 1e-9 || got.duration != 28*24*time.Hour || got.step != 7*24*time.Hour {
			t.Fatalf("%s: pacing = %+v, want midpoint of reported 28-day cycle", provider, got)
		}
	}
}

func TestPacingIgnoresInvalidOptionalPeriodStart(t *testing.T) {
	now := time.Date(2026, 2, 15, 0, 0, 0, 0, time.UTC)
	for _, start := range []string{`null`, `"bad-date"`, `{}`, `42`, `"2026-03-01T00:00:00Z"`, `"2026-03-02T00:00:00Z"`, `"2024-01-01T00:00:00Z"`} {
		body := `[{"provider_name":"Cursor","error":null,"is_success":true,"needs_reauth":false,"buckets":[{"id":"plan","label":"Plan","utilization":50,"starts_at":START,"resets_at":"2026-03-01T00:00:00Z"}]}]`
		providers, err := decodeUsage([]byte(strings.Replace(body, "START", start, 1)))
		if err != nil {
			t.Fatalf("optional start %s invalidated usage: %v", start, err)
		}
		got := pacing("Cursor", providers[0].Buckets[0], now)
		if !got.available || got.duration != 30*24*time.Hour {
			t.Fatalf("optional start %s: pacing = %+v, want fallback", start, got)
		}
	}
}

func TestPacingUsesOpenCodeGoWindows(t *testing.T) {
	now := time.Date(2026, 3, 1, 0, 0, 0, 0, time.UTC)
	for _, test := range []struct {
		name   string
		bucket Bucket
		want   time.Duration
	}{
		{"session", Bucket{ID: "session", Label: "5-Hour", Utilization: 50,
			ResetsAt: timePointer(now.Add(2*time.Hour + 30*time.Minute))}, 5 * time.Hour},
		{"weekly", Bucket{ID: "weekly", Label: "Weekly", Utilization: 50,
			ResetsAt: timePointer(now.Add(84 * time.Hour))}, 7 * 24 * time.Hour},
		{"monthly", Bucket{ID: "monthly", Label: "Monthly", Utilization: 50,
			ResetsAt: timePointer(time.Date(2026, 3, 15, 0, 0, 0, 0, time.UTC))}, 28 * 24 * time.Hour},
	} {
		t.Run(test.name, func(t *testing.T) {
			got := pacing("OpenCodeGo", test.bucket, now)
			if !got.available || got.duration != test.want || math.Abs(got.expected-50) > 1e-9 {
				t.Fatalf("pacing = %+v, want midpoint of %s window", got, test.want)
			}
		})
	}
}

func TestPacingUsesCLIProviderWindows(t *testing.T) {
	now := time.Date(2026, 3, 1, 0, 0, 0, 0, time.UTC)
	session := func(id string) Bucket {
		return Bucket{ID: id, Label: "5-Hour", Utilization: 50, ResetsAt: timePointer(now.Add(2*time.Hour + 30*time.Minute))}
	}
	weekly := func(id string) Bucket {
		return Bucket{ID: id, Label: "Weekly", Utilization: 50, ResetsAt: timePointer(now.Add(84 * time.Hour))}
	}
	for _, test := range []struct {
		provider string
		bucket   Bucket
		want     time.Duration
	}{
		{"MuseCode", session("session"), 5 * time.Hour},
		{"MuseCode", weekly("weekly"), 7 * 24 * time.Hour},
		{"Antigravity", session("session"), 5 * time.Hour},
		{"Antigravity", session("session_claude_gpt"), 5 * time.Hour},
		{"Antigravity", session("session_gemini_argon_wtu"), 5 * time.Hour},
		{"Antigravity", weekly("weekly"), 7 * 24 * time.Hour},
		{"Antigravity", weekly("weekly_claude_gpt"), 7 * 24 * time.Hour},
		{"Muse", weekly("weekly"), 7 * 24 * time.Hour},
	} {
		t.Run(test.provider+"/"+test.bucket.ID, func(t *testing.T) {
			got := pacing(test.provider, test.bucket, now)
			if !got.available || got.duration != test.want || math.Abs(got.expected-50) > 1e-9 {
				t.Fatalf("pacing = %+v, want midpoint of %s window", got, test.want)
			}
		})
	}
}
