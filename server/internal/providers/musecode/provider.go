package musecode

import (
	"bytes"
	"context"
	"errors"
	"os"
	"runtime"
	"time"

	"github.com/AaronFeledy/claude-usage-widget/server/internal/clirun"
	"github.com/AaronFeledy/claude-usage-widget/server/internal/usage"
	"github.com/AaronFeledy/claude-usage-widget/server/internal/winprofile"
)

const (
	providerName   = "MuseCode"
	cliName        = "muse"
	runTimeout     = 30 * time.Second
	minPollSpacing = 5 * time.Minute
	maxPollSpacing = 30 * time.Minute
	idlePollSpace  = 15 * time.Minute
	// fetchTimeout leaves the run its full timeout inside the poller's bound.
	fetchTimeout = runTimeout + 5*time.Second

	apiKeyMessage      = "Muse Code is signed in with an API key, which has no subscription allowance."
	noAllowanceMessage = "No Muse Code subscription allowance."
	notSignedInMessage = "Not signed in to Muse Code. Run muse to sign in."
	notFoundMessage    = "Muse Code CLI not found."
	unreadableMessage  = "Muse Code sign-in could not be read. Will retry."
	failedMessage      = "Muse Code usage could not be read. Will retry."
	timeoutMessage     = "Muse Code usage timed out. Will retry."
	changedMessage     = "Muse Code usage response changed."
)

var usageArgs = []string{"usage", "--json"}

// Options configures the Muse Code provider. It never reads or sends the
// sign-in token; usage comes only from the user's own muse CLI.
type Options struct {
	CredentialsPath string
	Environment     winprofile.Environment
	Run             clirun.Runner
}

type Provider struct {
	configured  string
	environment winprofile.Environment
	run         clirun.Runner
}

func NewProvider(opts Options) *Provider {
	environment := opts.Environment
	if environment.GOOS == "" {
		environment.GOOS = runtime.GOOS
	}
	if environment.Env == nil {
		environment.Env = os.Getenv
	}
	if environment.Home == "" {
		if home, err := os.UserHomeDir(); err == nil {
			environment.Home = home
		}
	}
	run := opts.Run
	if run == nil {
		run = clirun.Run
	}
	return &Provider{configured: opts.CredentialsPath, environment: environment, run: run}
}

func (p *Provider) Name() string { return providerName }

// PollPolicy spaces CLI runs: each poll starts a process.
func (p *Provider) PollPolicy() usage.PollPolicy {
	return usage.PollPolicy{MinSpacing: minPollSpacing, MaxSpacing: maxPollSpacing, IdleSpacing: idlePollSpace, FetchTimeout: fetchTimeout}
}

func (p *Provider) Fetch(ctx context.Context) (result usage.UsageData, fetchErr error) {
	state := "signed_out"
	var source *usage.AuthSource
	unreadable := false
	defer func() {
		result.Auth = usage.NewAuth(providerName, state, source)
		// An unreadable sign-in carries no command: signing in again may not help.
		if unreadable {
			result.Auth.SignInCommand = nil
			result.Auth.Checked = []usage.AuthChecked{{Kind: "cli", Name: cliName, Status: "unreadable"}}
		}
		result.ReauthCommand = result.Auth.SignInCommand
	}()
	data := usage.UsageData{ProviderName: providerName, PrimaryLabel: "5-Hour", SecondaryLabel: "Weekly"}
	authPath := p.authPath()
	signIn, err := readSignIn(authPath)
	switch {
	case errors.Is(err, errSignedOut):
		return failed(data, notSignedInMessage), nil
	case err != nil:
		unreadable = true
		return failed(data, unreadableMessage), nil
	}
	source = &usage.AuthSource{Kind: "cli", Name: cliName}
	state = "signed_in"
	// Clients keep last-good meters through a failed poll only while this
	// identity matches, so it is set before the run can fail.
	data.CredentialEpoch = usage.CredentialEpoch(providerName, authPath, signIn.email)
	switch signIn.mechanism {
	case mechanismAPIKey:
		return failed(data, apiKeyMessage), nil
	case mechanismOAuth:
	}
	binary, err := clirun.Resolve(p.binaryCandidates(), cliName)
	if err != nil {
		return failed(data, notFoundMessage), nil
	}
	output, err := p.run(ctx, clirun.Command{Path: binary, Args: usageArgs, Env: p.childEnv(), Timeout: runTimeout})
	switch {
	case err != nil && ctx.Err() != nil:
		return data, ctx.Err()
	case errors.Is(err, clirun.ErrTimeout):
		return ranFailed(data, timeoutMessage), nil
	case errors.Is(err, clirun.ErrOutputTooLarge):
		return ranFailed(data, changedMessage), nil
	case errors.Is(err, clirun.ErrStart):
		return failed(data, failedMessage), nil
	case err != nil:
		return ranFailed(data, failedMessage), nil
	}
	if output.ExitCode != 0 {
		if bytes.Contains(bytes.ToLower(output.Stderr), []byte("not logged in")) {
			state = "signed_out"
			source = nil
			return ranFailed(data, notSignedInMessage), nil
		}
		return ranFailed(data, failedMessage), nil
	}
	decoded, err := decodeReport(output.Stdout)
	if err != nil {
		return ranFailed(data, changedMessage), nil
	}
	switch decoded.reason {
	case "":
	case "api_key":
		return ranFailed(data, apiKeyMessage), nil
	case "no_allowance":
		return ranFailed(data, noAllowanceMessage), nil
	default:
		// server_sent_no_usage and unknown reasons keep the last good meters.
		return ranFailed(data, failedMessage), nil
	}
	if decoded.tier != "" {
		data.Subtitle = &decoded.tier
	}
	return data.WithBuckets(decoded.buckets), nil
}

// childEnv keeps the CLI non-interactive and on its subscription sign-in:
// META_API_KEY would switch it to API-key billing.
func (p *Provider) childEnv() []string {
	set := []string{"MUSE_NO_AUTO_UPDATE=1", "MUSE_LOGIN=0", "MUSE_LAUNCHER_INSTALL=0", "NO_COLOR=1"}
	if p.configured != "" {
		set = append(set, "MUSE_AUTH_PATH="+p.authPath())
	}
	return clirun.Env(os.Environ(), []string{"META_API_KEY"}, set...)
}

// failed reports a reading without meters. CLI failures never use the
// transient retry path, which would start extra processes within a minute.
func failed(data usage.UsageData, message string) usage.UsageData {
	data.FetchFailure = &usage.FetchFailure{Kind: usage.FailureOther}
	data.Error = &message
	return data
}

// ranFailed is failed for an attempt whose CLI process started, so the poller
// holds its spacing and a manual refresh cannot start another run at once.
func ranFailed(data usage.UsageData, message string) usage.UsageData {
	data = failed(data, message)
	data.FetchFailure.Responded = true
	return data
}

var _ usage.Provider = (*Provider)(nil)
var _ usage.PollPolicyProvider = (*Provider)(nil)
