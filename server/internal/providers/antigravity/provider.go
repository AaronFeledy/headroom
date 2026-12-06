package antigravity

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/AaronFeledy/claude-usage-widget/server/internal/clirun"
	"github.com/AaronFeledy/claude-usage-widget/server/internal/usage"
	"github.com/AaronFeledy/claude-usage-widget/server/internal/winprofile"
)

const (
	providerName = "Antigravity"
	cliName      = "agy"
	// runTimeout covers a cold start, which can take over a minute.
	runTimeout     = 90 * time.Second
	fetchTimeout   = runTimeout + 5*time.Second
	minPollSpacing = 5 * time.Minute
	maxPollSpacing = 30 * time.Minute
	idlePollSpace  = 15 * time.Minute

	notFoundMessage    = "Antigravity CLI (agy) not found."
	notSignedInMessage = "Not signed in to Antigravity. Run agy to sign in."
	failedMessage      = "Antigravity usage could not be read. Will retry."
	timeoutMessage     = "Antigravity usage timed out. Will retry."
	changedMessage     = "Antigravity usage response changed."
	updateMessage      = "Update the Antigravity CLI to 1.5.22 or newer to read its limits."
)

func signInRequired(text string) bool {
	text = strings.ToLower(text)
	return strings.Contains(text, "authentication required") || strings.Contains(text, "please sign in")
}

// Options configures the Antigravity provider. It never reads or sends the
// sign-in token; usage comes only from the user's own agy CLI.
type Options struct {
	Environment winprofile.Environment
	Run         clirun.Runner
}

type Provider struct {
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
	return &Provider{environment: environment, run: run}
}

func (p *Provider) Name() string { return providerName }

// PollPolicy spaces CLI runs: each poll starts a process that can take a
// minute, so the poller's fetch bound is raised to cover it.
func (p *Provider) PollPolicy() usage.PollPolicy {
	return usage.PollPolicy{MinSpacing: minPollSpacing, MaxSpacing: maxPollSpacing, IdleSpacing: idlePollSpace, FetchTimeout: fetchTimeout}
}

func (p *Provider) Fetch(ctx context.Context) (result usage.UsageData, fetchErr error) {
	state := "signed_out"
	var source *usage.AuthSource
	defer func() {
		result.Auth = usage.NewAuth(providerName, state, source)
		result.ReauthCommand = result.Auth.SignInCommand
	}()
	data := usage.UsageData{ProviderName: providerName, PrimaryLabel: "5-Hour", SecondaryLabel: "Weekly"}
	binary, err := clirun.Resolve(p.binaryCandidates(), cliName)
	if err != nil {
		return failed(data, notFoundMessage), nil
	}
	source = &usage.AuthSource{Kind: "cli", Name: cliName}
	state = "signed_in"
	// Clients keep last-good meters through a failed poll only while this
	// identity matches, so it is set before the run can fail.
	data.CredentialEpoch = usage.CredentialEpoch(providerName, binary)
	output, err := p.runUsage(ctx, binary)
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
	if output.ExitCode != 0 && strings.Contains(strings.ToLower(string(output.Stderr)), `unexpected argument "usage"`) {
		return ranFailed(data, updateMessage), nil
	}
	decoded, decodeErr := decodeEnvelope(output.Stdout)
	if signInRequired(string(output.Stderr)) || (decodeErr == nil && decoded.Status != "SUCCESS" && signInRequired(decoded.Error)) {
		state = "signed_out"
		source = nil
		return ranFailed(data, notSignedInMessage), nil
	}
	if output.ExitCode != 0 || (decodeErr == nil && decoded.Status != "SUCCESS") {
		return ranFailed(data, failedMessage), nil
	}
	if decodeErr != nil {
		return ranFailed(data, changedMessage), nil
	}
	buckets, err := decoded.buckets()
	if err != nil {
		return ranFailed(data, changedMessage), nil
	}
	return data.WithBuckets(buckets), nil
}

func (p *Provider) runUsage(ctx context.Context, binary string) (clirun.Result, error) {
	set := []string{"AGY_CLI_DISABLE_AUTO_UPDATE=true", "NO_COLOR=1"}
	shim, browser, err := browserShim()
	if err != nil {
		return clirun.Result{}, fmt.Errorf("%w: %w", clirun.ErrStart, err)
	}
	if shim != "" {
		defer os.RemoveAll(shim)
		path := shim
		// An empty PATH entry would mean the working directory.
		if inherited := os.Getenv("PATH"); inherited != "" {
			path += string(os.PathListSeparator) + inherited
		}
		set = append(set, "PATH="+path, "BROWSER="+browser)
	}
	return p.run(ctx, clirun.Command{
		Path:    binary,
		Args:    []string{"usage", "--json"},
		Env:     clirun.Env(os.Environ(), nil, set...),
		Timeout: runTimeout,
	})
}

// binaryCandidates lists the installer locations checked before PATH.
func (p *Provider) binaryCandidates() []string {
	if p.environment.GOOS == "windows" {
		if local := p.environment.Env("LOCALAPPDATA"); local != "" {
			return []string{filepath.Join(local, "agy", "bin", "agy.exe")}
		}
		return nil
	}
	return []string{filepath.Join(p.environment.Home, ".local", "bin", "agy"), "/opt/homebrew/bin/agy", "/usr/local/bin/agy"}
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
