package antigravity

import (
	"context"
	"errors"
	"fmt"
	"os"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/AaronFeledy/claude-usage-widget/server/internal/clirun"
	"github.com/AaronFeledy/claude-usage-widget/server/internal/usage"
	"github.com/AaronFeledy/claude-usage-widget/server/internal/winprofile"
	"github.com/AaronFeledy/claude-usage-widget/server/providercli"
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
	copySignInPrefix   = "Not signed in to Antigravity. Run: "
	copyUpdateMessage  = "Headroom's copy of agy is too old. Run: headroom providers install antigravity"

	originUser    = "user"
	originManaged = "managed"
)

func signInRequired(text string) bool {
	text = strings.ToLower(text)
	return strings.Contains(text, "authentication required") || strings.Contains(text, "please sign in")
}

// Options configures the Antigravity provider. It never reads or sends the
// sign-in token; usage comes only from running agy. Search's empty Tool, GOOS,
// Home, and Env are filled from Environment. CopySignInCommand is the sign-in
// command reported while Headroom's copy is in use; empty means the copy's
// path form.
type Options struct {
	Environment       winprofile.Environment
	Search            providercli.Search
	CopySignInCommand string
	Run               clirun.Runner
	Now               func() time.Time
}

type Provider struct {
	search            providercli.Search
	copySignInCommand string
	run               clirun.Runner
	now               func() time.Time
	creditsMu         sync.Mutex
	credits           creditsCache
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
	search := opts.Search
	if search.Tool.ID == "" {
		search.Tool, _ = providercli.Lookup("antigravity")
	}
	if search.GOOS == "" {
		search.GOOS = environment.GOOS
	}
	if search.Home == "" {
		search.Home = environment.Home
	}
	if search.Env == nil {
		search.Env = environment.Env
	}
	run := opts.Run
	if run == nil {
		run = clirun.Run
	}
	now := opts.Now
	if now == nil {
		now = func() time.Time { return time.Now().UTC() }
	}
	return &Provider{search: search, copySignInCommand: opts.CopySignInCommand, run: run, now: now}
}

// CLIStatus reports which agy the provider would run and where Headroom's
// copy belongs. It only reads.
func (p *Provider) CLIStatus() providercli.Status { return p.search.Status() }

func (p *Provider) Name() string { return providerName }

// PollPolicy spaces CLI runs: each poll starts a process that can take a
// minute, so the poller's fetch bound is raised to cover it.
func (p *Provider) PollPolicy() usage.PollPolicy {
	return usage.PollPolicy{MinSpacing: minPollSpacing, MaxSpacing: maxPollSpacing, IdleSpacing: idlePollSpace, FetchTimeout: fetchTimeout}
}

func (p *Provider) Fetch(ctx context.Context) (result usage.UsageData, fetchErr error) {
	state := "signed_out"
	var source *usage.AuthSource
	var found providercli.Found
	defer func() {
		result.Auth = usage.NewAuth(providerName, state, source)
		if result.Auth.SignInCommand != nil {
			result.Auth.SignInCommand = p.signInCommand(found)
		}
		result.ReauthCommand = result.Auth.SignInCommand
	}()
	data := usage.UsageData{ProviderName: providerName, PrimaryLabel: "5-Hour", SecondaryLabel: "Weekly"}
	found, err := p.search.Locate()
	if err != nil {
		return failed(data, notFoundMessage), nil
	}
	source = &usage.AuthSource{Kind: "cli", Name: cliName}
	state = "signed_in"
	// Clients keep last-good meters through a failed poll only while this
	// identity matches, so it is set before the run can fail. The copy's
	// platform folder survives an update of the copy.
	notSignedIn, tooOld := notSignedInMessage, updateMessage
	if found.Origin == originManaged {
		data.CredentialEpoch = usage.CredentialEpoch(providerName, "headroom-copy", found.Dir)
		notSignedIn, tooOld = copySignInPrefix+*p.signInCommand(found), copyUpdateMessage
	} else {
		data.CredentialEpoch = usage.CredentialEpoch(providerName, found.Path)
	}
	output, err := p.runUsage(ctx, found.Path)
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
		return ranFailed(data, tooOld), nil
	}
	decoded, decodeErr := decodeEnvelope(output.Stdout)
	if signInRequired(string(output.Stderr)) || (decodeErr == nil && decoded.Status != "SUCCESS" && signInRequired(decoded.Error)) {
		state = "signed_out"
		source = nil
		return ranFailed(data, notSignedIn), nil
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
	data = data.WithBuckets(buckets)
	p.attachCredits(ctx, found.Path, &data)
	return data, nil
}

func (p *Provider) runUsage(ctx context.Context, binary string) (clirun.Result, error) {
	return p.runCLI(ctx, binary, []string{"usage", "--json"}, runTimeout)
}

func (p *Provider) runCLI(ctx context.Context, binary string, args []string, timeout time.Duration) (clirun.Result, error) {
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
		Args:    args,
		Env:     clirun.Env(os.Environ(), nil, set...),
		Timeout: timeout,
	})
}

// signInCommand is the command that signs in the agy found: none when there
// is none, agy for the user's own, and Headroom's command or the copy's path
// form for the copy.
func (p *Provider) signInCommand(found providercli.Found) *string {
	command := cliName
	switch found.Origin {
	case originUser:
	case originManaged:
		command = p.copySignInCommand
		if command == "" {
			command = providercli.SignInCommand(p.search.GOOS, found.Path)
		}
	default:
		return nil
	}
	return &command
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
