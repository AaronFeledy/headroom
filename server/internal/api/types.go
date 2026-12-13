package api

import (
	"context"
	"time"

	"github.com/AaronFeledy/claude-usage-widget/server/internal/activity"
	"github.com/AaronFeledy/claude-usage-widget/server/internal/poller"
	"github.com/AaronFeledy/claude-usage-widget/server/internal/resetauto"
	"github.com/AaronFeledy/claude-usage-widget/server/internal/usage"
)

const DefaultVersion = "dev"

type Cache interface {
	Snapshot() []poller.Entry
	Get(string) (poller.Entry, bool)
}

type CursorCredentials interface {
	SetDesktopCookie(string, string)
	SetAccessToken(string) error
}

// MuseCredentials takes a muse.ai hatch_sess value pushed by a desktop.
type MuseCredentials interface {
	SetDesktopCookie(value, sourceName string)
}

type GrokCredentials interface {
	SetCookieHeader(string)
}

type ProviderResetter interface {
	ResetAttemptStatus(string) (known, blocked bool)
	ConsumeResetCredit(context.Context, string, string, string) (outcome string, ambiguous bool, err error)
}

// Claude can durably resolve a validated rejection without a provider request.
// This optional interface leaves other provider reset contracts unchanged.
type ProviderResetRejectionFinalizer interface {
	RecordResetNotSubmitted(context.Context, string, string) error
}

// ProviderKindResetter optionally redeems one specific banked-reset kind.
// Providers without it keep the legacy whole-bank contract untouched.
type ProviderKindResetter interface {
	ConsumeResetCreditKind(context.Context, string, string, string, string) (outcome string, ambiguous bool, err error)
}

type ProviderPoller interface {
	PollProvider(context.Context, string) (poller.Entry, bool, error)
	UpdateCredentials(context.Context, string, func() error) (poller.Entry, bool, error)
}

type Options struct {
	Activity             *activity.Store
	Cache                Cache
	Cursor               CursorCredentials
	Grok                 GrokCredentials
	Muse                 MuseCredentials
	Codex                ProviderResetter
	Claude               ProviderResetter
	Poller               ProviderPoller
	Logger               Logger
	AuthToken            string
	TLSCertificateSHA256 string
	Version              string
	ProviderNames        []string
	Enablement           ProviderEnablement
	ProviderControl      ProviderControl
	Admission            *ProviderAdmission
	// Reset is the process-wide reset gate. Nil builds one for this handler.
	Reset *ResetCore
	// Automation owns automatic-reset state. Nil reports a null key.
	Automation *resetauto.Automation
}

type Logger interface {
	InfoContext(context.Context, string, ...any)
	ErrorContext(context.Context, string, ...any)
}

type healthResponse struct {
	Status    string           `json:"status"`
	Version   string           `json:"version"`
	Providers []providerHealth `json:"providers"`
}

type providerHealth struct {
	Name            string  `json:"name"`
	OK              bool    `json:"ok"`
	FetchedAt       *string `json:"fetched_at"`
	AccountPresence string  `json:"account_presence"`
}

type errorResponse struct {
	Error string `json:"error"`
}

type credentialResponse struct {
	Provider  string          `json:"provider"`
	Refetched bool            `json:"refetched"`
	Usage     usage.UsageData `json:"usage"`
}

func formatFetchedAt(t time.Time) *string {
	formatted := t.UTC().Format(time.RFC3339)
	return &formatted
}
