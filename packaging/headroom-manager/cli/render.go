package cli

import (
	"fmt"
	"math"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

type warningState struct {
	level  int
	window string
}

func render(providers []Provider, now time.Time, color bool, warnings map[string]warningState) string {
	return renderWithWidth(providers, now, color, warnings, 80)
}

func renderWithWidth(providers []Provider, now time.Time, color bool, warnings map[string]warningState, width int) string {
	if width <= 0 {
		width = 80
	}
	barWidth := 20
	if width < 68 {
		barWidth = max(10, 20-(68-width))
	}
	wrapWidth := max(48, min(width-2, 120))
	var output strings.Builder
	active := make(map[string]bool)
	fmt.Fprintf(&output, "Headroom  %s\n", now.Local().Format("15:04:05"))
	if len(providers) == 0 {
		clear(warnings)
		output.WriteString("No enabled providers.\n")
		return output.String()
	}
	// Providers the server has never found a sign-in for stay out of the
	// dashboard; they matter only when nothing else can be shown.
	shown := make([]Provider, 0, len(providers))
	for _, provider := range providers {
		if !provider.AccountAbsent {
			shown = append(shown, provider)
		}
	}
	if len(shown) == 0 {
		clear(warnings)
		output.WriteString(renderNoAccounts(providers))
		return output.String()
	}
	for _, provider := range shown {
		name := displayName(provider.ProviderName)
		fmt.Fprintf(&output, "\n%s", terminalText(name))
		if provider.Subtitle != nil && strings.TrimSpace(*provider.Subtitle) != "" {
			fmt.Fprintf(&output, "  %s", terminalText(*provider.Subtitle))
		}
		output.WriteByte('\n')
		message := ""
		if provider.Error != nil {
			message = *provider.Error
			fmt.Fprintf(&output, "  Error: %s\n", terminalText(message))
		}
		if provider.Auth != nil && provider.Auth.State != "signed_in" {
			// The server's error often names the command already; print only new hints.
			if command := provider.Auth.SignInCommand; command != nil && !strings.Contains(message, *command) {
				fmt.Fprintf(&output, "  Run: %s\n", terminalText(*command))
			}
			if url := provider.Auth.SignInURL; url != nil && !strings.Contains(message, *url) {
				fmt.Fprintf(&output, "  Sign in: %s\n", terminalText(*url))
			}
		}
		if provider.Error != nil {
			// An unavailable provider has not recovered or removed its meters.
			prefix := strings.ToLower(provider.ProviderName) + "\x00"
			for key := range warnings {
				if strings.HasPrefix(key, prefix) {
					active[key] = true
				}
			}
			if provider.NeedsReauth {
				output.WriteString("  Sign-in required\n")
			} else if provider.Auth == nil || provider.Auth.State == "signed_in" {
				if status := retryStatusLine(provider.fetchedAt, provider.nextAttemptAt, now); status != "" {
					fmt.Fprintf(&output, "  %s\n", status)
				}
			}
			continue
		}
		if len(provider.Buckets) == 0 {
			output.WriteString("  No usage meters.\n")
		}
		detailsRendered, detailsPlain := renderDetailsWithPlain(provider.UsageDetails, wrapWidth)
		hasRichCredits := provider.UsageDetails != nil && creditBalanceRenderable(provider.UsageDetails.Credits)
		for _, bucket := range provider.Buckets {
			if statusOnly(bucket) {
				if bucket.ID == "credits" && hasRichCredits {
					continue
				}
				fmt.Fprintf(&output, "  %s", terminalText(bucket.Label))
				if bucket.StatusText != nil {
					fmt.Fprintf(&output, ": %s", terminalText(*bucket.StatusText))
				}
				output.WriteByte('\n')
				if bucket.DetailText != nil && !hasRichEquivalentPlain(detailsPlain, *bucket.DetailText) {
					fmt.Fprintf(&output, "    %s\n", terminalText(*bucket.DetailText))
				}
				continue
			}
			pace := pacing(provider.Type(), bucket, now.UTC())
			key := strings.ToLower(provider.ProviderName) + "\x00" + bucket.ID
			window := ""
			if bucket.ResetsAt != nil {
				window = bucket.ResetsAt.UTC().Format(time.RFC3339Nano)
			}
			previous, initialized := warnings[key]
			if previous.window != window {
				previous.level = 0
			}
			severity := previous.level
			// Keep the last assessment while a known window awaits replacement.
			// Percentage-only fallback on an expired reading creates false alerts.
			expired := initialized && previous.window == window && bucket.ResetsAt != nil && !bucket.ResetsAt.After(now)
			if bucket.serverLevel != nil {
				severity = *bucket.serverLevel
			} else if !expired {
				severity = warningLevel(bucket.Utilization, pace, previous.level)
			}
			warnings[key] = warningState{level: severity, window: window}
			active[key] = true
			level := colored(warningNames[severity], severity, color)
			filled := int(math.Round(bucket.Utilization * float64(barWidth) / 100))
			if filled < 0 {
				filled = 0
			}
			if filled > barWidth {
				filled = barWidth
			}
			label := terminalText(bucket.Label)
			if utf8.RuneCountInString(label) > 18 {
				// A long label gets its own line so the bar and pace ruler stay aligned.
				fmt.Fprintf(&output, "  %s\n", label)
				label = ""
			}
			fmt.Fprintf(&output, "  %-18s [%s%s] %5.1f%% used  %s\n", label,
				colored(strings.Repeat("#", filled), severity, color), strings.Repeat("-", barWidth-filled), bucket.Utilization, level)
			if pace.available {
				position := min(barWidth-1, max(0, int(math.Round(pace.expected*float64(barWidth)/100))))
				ruler := []rune(strings.Repeat(" ", barWidth))
				for elapsed := pace.step; elapsed > 0 && elapsed < pace.duration; elapsed += pace.step {
					tick := min(barWidth-1, int(math.Round(float64(barWidth)*float64(elapsed)/float64(pace.duration))))
					ruler[tick] = '·'
				}
				ruler[position] = '^'
				fmt.Fprintf(&output, "  %18s  %s  %s\n", "", string(ruler), pace.label)
			}
			parts := []string{fmt.Sprintf("%.1f%% left", 100-bucket.Utilization), countdown(bucket.ResetsAt, now)}
			if bucket.StatusText != nil && strings.TrimSpace(*bucket.StatusText) != "" {
				parts = append(parts, terminalText(*bucket.StatusText))
			}
			fmt.Fprintf(&output, "  %18s   %s\n", "", strings.Join(parts, " · "))
			if bucket.DetailText != nil && !hasRichEquivalentPlain(detailsPlain, *bucket.DetailText) {
				fmt.Fprintf(&output, "    %s\n", terminalText(*bucket.DetailText))
			}
		}
		output.WriteString(detailsRendered)
		if credits := provider.RateLimitResetCredits; credits != nil && credits.AvailableCount > 0 {
			noun := "resets"
			if credits.AvailableCount == 1 {
				noun = "reset"
			}
			fmt.Fprintf(&output, "  %d banked %s%s\n", credits.AvailableCount, noun, bankedKindBreakdown(credits))
		}
		if automation := provider.ResetAutomation; automation != nil && automation.Armed {
			line := "  automatic reset set"
			if automation.WindowEndsAt != nil {
				line += " until " + countdown(automation.WindowEndsAt, now)
			}
			output.WriteString(line + "\n")
		}
	}
	for key := range warnings {
		if !active[key] {
			delete(warnings, key)
		}
	}
	return output.String()
}

func displayName(name string) string {
	if strings.EqualFold(name, "Codex") {
		return "ChatGPT"
	}
	if strings.EqualFold(name, "OpenCodeGo") {
		return "OpenCode Go"
	}
	if strings.EqualFold(name, "MuseCode") {
		return "Muse Code"
	}
	return name
}

// renderNoAccounts lists how to sign in to each enabled provider when the
// server has found no account for any of them.
func renderNoAccounts(providers []Provider) string {
	var output strings.Builder
	output.WriteString("No provider sign-ins found yet. Sign in to one of these and it appears here:\n")
	for _, provider := range providers {
		var hints []string
		if provider.Auth != nil && provider.Auth.SignInCommand != nil {
			hints = append(hints, "Run: "+terminalText(*provider.Auth.SignInCommand))
		}
		if provider.Auth != nil && provider.Auth.SignInURL != nil {
			hints = append(hints, "Sign in: "+terminalText(*provider.Auth.SignInURL))
		}
		line := "  " + terminalText(displayName(provider.ProviderName))
		if len(hints) > 0 {
			line = fmt.Sprintf("  %-12s %s", terminalText(displayName(provider.ProviderName)), strings.Join(hints, " · "))
		}
		output.WriteString(line + "\n")
	}
	return output.String()
}

// bankedKindBreakdown names where banked resets came from, but only when the
// server's kind counts reconcile with the total it also reported.
func bankedKindBreakdown(credits *RateLimitResetCredits) string {
	var parts []string
	var name string
	var total int64
	for _, kind := range credits.Kinds {
		if kind.AvailableCount <= 0 {
			continue
		}
		name = strings.TrimSuffix(kind.Label, " reset")
		if name == "" {
			name = kind.Label
		}
		total += kind.AvailableCount
		parts = append(parts, fmt.Sprintf("%d %s", kind.AvailableCount, name))
	}
	if len(parts) == 0 || total != credits.AvailableCount {
		return ""
	}
	if len(parts) == 1 {
		// The existing line already carries the total, so name its sole source.
		return " (" + name + ")"
	}
	return " (" + strings.Join(parts, ", ") + ")"
}

func retryStatusLine(fetchedAt, nextAttemptAt, now time.Time) string {
	if nextAttemptAt.IsZero() {
		return ""
	}
	var parts []string
	if !fetchedAt.IsZero() {
		if elapsed := now.Sub(fetchedAt); elapsed >= time.Minute {
			parts = append(parts, "Last checked "+formatMinutes(int64(elapsed/time.Minute))+" ago")
		}
	}
	if remaining := nextAttemptAt.Sub(now); remaining > 0 {
		wait := "under 1m"
		if remaining >= time.Minute {
			seconds := int64(math.Ceil(remaining.Seconds()))
			wait = formatMinutes((seconds + 59) / 60)
		}
		localNow, localRetry := now.Local(), nextAttemptAt.Local()
		clock := localRetry.Format("15:04")
		if localNow.Year() != localRetry.Year() || localNow.YearDay() != localRetry.YearDay() {
			clock = localRetry.Format("Jan 2 15:04")
		}
		parts = append(parts, fmt.Sprintf("Next retry in %s (%s)", wait, clock))
	} else if len(parts) > 0 {
		parts = append(parts, "Retrying soon")
	}
	return strings.Join(parts, " · ")
}

func formatMinutes(minutes int64) string {
	if minutes >= 1440 {
		return fmt.Sprintf("%dd %dh", minutes/1440, minutes%1440/60)
	}
	if minutes >= 60 {
		return fmt.Sprintf("%dh %dm", minutes/60, minutes%60)
	}
	return fmt.Sprintf("%dm", minutes)
}

func countdown(reset *time.Time, now time.Time) string {
	if reset == nil {
		return "No scheduled reset"
	}
	seconds := int64(math.Ceil(reset.Sub(now.UTC()).Seconds()))
	if seconds <= 0 {
		return "Reset pending"
	}
	return "Resets in " + formatMinutes((seconds+59)/60)
}

func colored(value string, severity int, enabled bool) string {
	if !enabled {
		return value
	}
	colors := []string{"\x1b[38;2;189;147;249m", "\x1b[38;2;241;250;140m", "\x1b[38;2;255;184;108m", "\x1b[38;2;255;85;85m"}
	return colors[severity] + value + "\x1b[0m"
}

// Provider strings are untrusted. Never allow them to issue terminal commands,
// rewrite earlier lines, or hide text with bidirectional/format controls.
func terminalText(value string) string {
	var output strings.Builder
	count, whitespace := 0, false
	for _, character := range value {
		if unicode.IsSpace(character) {
			whitespace = output.Len() > 0
			continue
		}
		if unicode.IsControl(character) || unicode.In(character, unicode.Cf) {
			continue
		}
		if count >= 79 {
			output.WriteRune('…')
			break
		}
		if whitespace {
			output.WriteByte(' ')
			count++
			whitespace = false
			if count >= 79 {
				output.WriteRune('…')
				break
			}
		}
		output.WriteRune(character)
		count++
	}
	return output.String()
}
