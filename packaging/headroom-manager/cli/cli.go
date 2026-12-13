// Package cli implements the public Headroom command-line interface.
package cli

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"runtime"
	"strings"
	"time"
)

type CommandFunc func(context.Context, []string) error
type ServeFunc func(context.Context, []string, []string, *slog.Logger, string, io.Reader, io.Writer) error
type SSHFunc func(context.Context, string, []string, []byte) ([]byte, []byte, error)
type LocalSnapshot struct {
	Body     []byte
	Status   string
	LastGood time.Time
}
type LocalFetchFunc func(context.Context) (LocalSnapshot, error)

// Only absence of an existing desktop permits ordinary localhost discovery.
// A failed private bridge must never silently change the selected transport.
var ErrLocalUnavailable = errors.New("local desktop is not running")

type Options struct {
	Args, Env                       []string
	Stdin                           io.Reader
	Stdout, Stderr                  io.Writer
	Version                         string
	HTTPClient                      *http.Client
	Now                             func() time.Time
	IsTerminal                      func(io.Writer) bool
	WatchInterval                   time.Duration
	RunSSH                          SSHFunc
	FetchLocal                      LocalFetchFunc
	Serve                           ServeFunc
	Update, Desktop, Pair, Accounts CommandFunc
	Providers                       CommandFunc
	tlsSession                      *tlsSession
	startupLook                     *lookAction
}

func Run(ctx context.Context, options Options) error {
	options = options.defaults()
	defer func() {
		for _, entry := range options.tlsSession.entries {
			entry.client.CloseIdleConnections()
		}
	}()
	if len(options.Args) > 0 {
		// Older Linux desktop autostart entries invoked the public command with
		// --background. Keep that exact leading argument on the desktop path now
		// that the public command is the CLI.
		if options.Args[0] == "--background" {
			if options.Desktop == nil {
				return errors.New("desktop launch is unavailable in this Headroom build")
			}
			return options.Desktop(ctx, options.Args)
		}
		switch options.Args[0] {
		case "guard":
			return runGuard(ctx, options, options.Args[1:])
		case "serve":
			if options.Serve == nil {
				return errors.New("serve is unavailable in this Headroom build")
			}
			logger := slog.New(slog.NewTextHandler(options.Stderr, &slog.HandlerOptions{Level: slog.LevelInfo}))
			return options.Serve(ctx, options.Args[1:], options.Env, logger, options.Version, options.Stdin, options.Stdout)
		case "update", "self-update":
			if options.Update == nil {
				return errors.New("update is unavailable in this Headroom build")
			}
			return options.Update(ctx, options.Args[1:])
		case "desktop":
			if options.Desktop == nil {
				return errors.New("desktop launch is unavailable in this Headroom build")
			}
			return options.Desktop(ctx, options.Args[1:])
		case "pair":
			if options.Pair == nil {
				return errors.New("pairing is unavailable in this Headroom build")
			}
			return options.Pair(ctx, options.Args[1:])
		case "accounts":
			if options.Accounts == nil {
				return errors.New("accounts is unavailable in this Headroom build")
			}
			return options.Accounts(ctx, options.Args[1:])
		case "providers":
			if options.Providers == nil {
				return errors.New("providers is unavailable in this Headroom build")
			}
			return options.Providers(ctx, options.Args[1:])
		case "version":
			if len(options.Args) != 1 {
				return errors.New("version does not accept arguments")
			}
			_, err := fmt.Fprintln(options.Stdout, options.Version)
			return err
		case "help":
			if len(options.Args) == 1 {
				options.Args = []string{"--help"}
			} else if len(options.Args) == 2 {
				return runSubcommandHelp(ctx, options, options.Args[1])
			} else {
				return errors.New("usage: headroom help [command]")
			}
		}
	}
	return runDashboard(ctx, options)
}

func runSubcommandHelp(ctx context.Context, options Options, subcommand string) error {
	switch subcommand {
	case "guard":
		return runGuard(ctx, options, []string{"--help"})
	case "serve":
		if options.Serve == nil {
			return errors.New("serve is unavailable in this Headroom build")
		}
		logger := slog.New(slog.NewTextHandler(options.Stderr, &slog.HandlerOptions{Level: slog.LevelInfo}))
		return options.Serve(ctx, []string{"--help"}, options.Env, logger, options.Version, options.Stdin, options.Stdout)
	case "update", "self-update":
		if options.Update == nil {
			return errors.New("update is unavailable in this Headroom build")
		}
		return options.Update(ctx, []string{"--help"})
	case "pair":
		if options.Pair == nil {
			return errors.New("pairing is unavailable in this Headroom build")
		}
		return options.Pair(ctx, []string{"--help"})
	case "accounts":
		if options.Accounts == nil {
			return errors.New("accounts is unavailable in this Headroom build")
		}
		return options.Accounts(ctx, []string{"--help"})
	case "providers":
		if options.Providers == nil {
			return errors.New("providers is unavailable in this Headroom build")
		}
		return options.Providers(ctx, []string{"--help"})
	case "desktop":
		_, err := fmt.Fprintln(options.Stdout, "Usage: headroom desktop [--background]")
		return err
	case "version":
		_, err := fmt.Fprintln(options.Stdout, "Usage: headroom version")
		return err
	default:
		return fmt.Errorf("unknown command %q", subcommand)
	}
}

type dashboardFlags struct {
	once, watch, json, plain, weeklyOnly bool
	url, ssh                             string
}

func runDashboard(ctx context.Context, options Options) error {
	set := flag.NewFlagSet("headroom", flag.ContinueOnError)
	set.SetOutput(options.Stderr)
	var flags dashboardFlags
	set.BoolVar(&flags.once, "once", false, "print one snapshot and exit")
	set.BoolVar(&flags.watch, "watch", false, "refresh until interrupted")
	set.BoolVar(&flags.json, "json", false, "write the API response as JSON")
	set.BoolVar(&flags.plain, "plain", false, "disable color and terminal refresh controls")
	set.BoolVar(&flags.weeklyOnly, "weekly-only", false, "show weekly meters only")
	set.StringVar(&flags.url, "url", "", "HTTP(S) server base URL")
	set.StringVar(&flags.ssh, "ssh", "", "SSH destination ([user@]host[:port])")
	showVersion := set.Bool("version", false, "print Headroom version")
	set.Usage = func() {
		fmt.Fprintln(options.Stderr, "Usage: headroom [dashboard options]\n       headroom guard [options] PROVIDER METER MIN_LEFT\n       headroom serve [server options]\n       headroom update [--this-install-only [--version VERSION] | --reconcile]\n       headroom desktop\n       headroom pair windows-wsl [pairing options]\n       headroom accounts list [--config PATH] [--json]\n       headroom accounts add claude <id> [--label LABEL] [--config-dir DIR] [--config PATH]\n       headroom accounts login claude <id> [--config PATH]\n       headroom accounts set claude <id> [--label LABEL] [--enable | --disable] [--config PATH]\n       headroom accounts remove claude <id> [--config PATH]\n       headroom providers list [--config PATH]\n       headroom providers enable <id> [--accept-terms] [--install-cli | --no-install-cli] [--config PATH]\n       headroom providers disable <id> [--config PATH]\n       headroom providers install <id> [--yes]\n       headroom providers uninstall <id>\n       headroom providers login <id>\n       headroom version")
		set.PrintDefaults()
		fmt.Fprintln(options.Stderr, "The live terminal dashboard can request a Muse reading on startup; one-shot, plain, JSON, and piped output do not.")
		fmt.Fprintln(options.Stderr, "Remote authentication requires HTTPS: HEADROOM_AUTH_TOKEN or HEADROOM_AUTH_TOKEN_FILE")
		fmt.Fprintln(options.Stderr, "Token files require owner-only permissions on Linux/macOS; use HEADROOM_AUTH_TOKEN on Windows.")
	}
	if err := set.Parse(options.Args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	if *showVersion {
		_, err := fmt.Fprintln(options.Stdout, options.Version)
		return err
	}
	if set.NArg() != 0 {
		return fmt.Errorf("unexpected argument %q", set.Arg(0))
	}
	if flags.once && flags.watch {
		return errors.New("--once and --watch cannot be combined")
	}
	if flags.url != "" && flags.ssh != "" {
		return errors.New("--url and --ssh cannot be combined")
	}
	if flags.url != "" {
		if _, err := usageURL(flags.url); err != nil {
			return err
		}
		if _, err := readToken(options.Env); err != nil {
			return err
		}
	}
	if flags.ssh != "" {
		if _, err := parseSSH(flags.ssh); err != nil {
			return err
		}
	}
	terminal := options.IsTerminal(options.Stdout) && envValue(options.Env, "TERM") != "dumb"
	terminal, restoreTerminal := prepareDashboardTerminal(options.Stdout, terminal)
	defer restoreTerminal()
	color := terminal && !flags.plain && !envPresent(options.Env, "NO_COLOR")
	watch := flags.watch || (!flags.once && !flags.plain && !flags.json && terminal)
	live := watch && terminal && !flags.plain && !flags.json
	// Only file-backed terminals can report a new width after a resize.
	var terminalFile *os.File
	if terminal {
		terminalFile, _ = options.Stdout.(*os.File)
	}
	resizeEvents, stopResize := watchTerminalResize(live && terminalFile != nil)
	defer stopResize()
	var look lookAction
	if live {
		options.startupLook = &look
	}
	warnings := make(map[string]warningState)
	var lastUsage []Provider
	var lastGood time.Time
	haveSnapshot := false
	lastOffline := false
	var lastFetchErr error
	renderFrame := func(now time.Time, offline bool, fetchErr error) error {
		width := terminalWidth(terminalFile)
		var frame strings.Builder
		if offline {
			message := "Usage unavailable"
			if haveSnapshot && !lastGood.IsZero() {
				age := max(time.Duration(0), now.Sub(lastGood).Round(time.Second))
				message = fmt.Sprintf("Offline · last good readings %s ago", age)
			}
			if watch {
				message += " · retrying"
			}
			if fetchErr != nil && !haveSnapshot {
				if reason := terminalText(fetchErr.Error()); reason != "" {
					message += " (" + reason + ")"
				}
			}
			if flags.json {
				if _, err := fmt.Fprintln(options.Stderr, message); err != nil {
					return err
				}
			} else {
				frame.WriteString(message)
				frame.WriteByte('\n')
			}
		}
		if !flags.json && haveSnapshot {
			frame.WriteString(renderWithWidth(lastUsage, now, color, warnings, width))
		}
		if !flags.json {
			if live {
				var liveOut strings.Builder
				liveOut.WriteString("\x1b[H")
				body := frame.String()
				if body != "" {
					for _, line := range strings.Split(strings.TrimSuffix(body, "\n"), "\n") {
						liveOut.WriteString(line)
						liveOut.WriteString("\x1b[K\n")
					}
				}
				liveOut.WriteString("\x1b[J")
				if _, err := io.WriteString(options.Stdout, liveOut.String()); err != nil {
					return err
				}
			} else if frame.Len() > 0 {
				if _, err := io.WriteString(options.Stdout, frame.String()); err != nil {
					return err
				}
			}
		}
		return nil
	}
	for {
		select {
		case <-ctx.Done():
			return nil
		default:
		}
		snapshot, usage, fetchErr := fetchUsage(ctx, options, flags)
		if ctx.Err() != nil {
			return nil
		}
		now := options.Now()
		offline := fetchErr != nil || (snapshot.Status != "" && snapshot.Status != "ready")
		if fetchErr != nil && !watch {
			return fetchErr
		}
		if fetchErr == nil {
			lastUsage, haveSnapshot = usage, len(usage) > 0 || !offline
			if !snapshot.LastGood.IsZero() {
				lastGood = snapshot.LastGood
			} else if !offline {
				lastGood = now
			}
		}
		lastOffline, lastFetchErr = offline, fetchErr
		if err := renderFrame(now, offline, fetchErr); err != nil {
			return err
		}
		if flags.json && fetchErr == nil {
			// Emit only valid API snapshots. Retry diagnostics stay on stderr.
			if _, err := options.Stdout.Write(append(snapshot.Body, '\n')); err != nil {
				return err
			}
		}
		if options.startupLook != nil {
			options.startupLook = nil
			if look != nil && fetchErr == nil && hasMuse(usage) {
				stopLook := look.start(ctx)
				defer stopLook()
			}
		}
		if !watch {
			return nil
		}
		timer := time.NewTimer(options.WatchInterval)
	waitLoop:
		for {
			select {
			case <-ctx.Done():
				timer.Stop()
				return nil
			case _, ok := <-resizeEvents:
				if !ok {
					resizeEvents = nil
					continue
				}
				if err := renderFrame(options.Now(), lastOffline, lastFetchErr); err != nil {
					timer.Stop()
					return err
				}
			case <-timer.C:
				break waitLoop
			}
		}
	}
}

func envPresent(env []string, name string) bool {
	for _, entry := range env {
		key, _, ok := strings.Cut(entry, "=")
		if ok && (key == name || runtime.GOOS == "windows" && strings.EqualFold(key, name)) {
			return true
		}
	}
	return false
}

func envValue(env []string, name string) string {
	for index := len(env) - 1; index >= 0; index-- {
		key, value, found := strings.Cut(env[index], "=")
		if found && (key == name || runtime.GOOS == "windows" && strings.EqualFold(key, name)) {
			return value
		}
	}
	return ""
}
