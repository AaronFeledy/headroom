package accounts

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/AaronFeledy/claude-usage-widget/packaging/headroom-manager/internal/providertool"
	"github.com/AaronFeledy/claude-usage-widget/server/providercli"
	"golang.org/x/term"
)

// Tools finds, installs, and removes the CLI a provider runs. IDs passed in
// always have a providercli descriptor.
type Tools interface {
	Status(id string) providercli.Status
	Locate(id string) (providercli.Found, error)
	Install(ctx context.Context, id string, progress func(providertool.Event)) (providertool.Result, error)
	Remove(ctx context.Context, id string) (bool, error)
}

// hostTools looks and installs where a server with the same environment looks.
type hostTools struct{ env []string }

func (h hostTools) search(id string) providercli.Search {
	tool, _ := providercli.Lookup(id)
	homeVariable := "HOME"
	if runtime.GOOS == "windows" {
		homeVariable = "USERPROFILE"
	}
	lookup := func(name string) string { return envValue(h.env, name) }
	return providercli.Search{Tool: tool, Home: lookup(homeVariable), Env: lookup}
}

func (h hostTools) Status(id string) providercli.Status { return h.search(id).Status() }

func (h hostTools) Locate(id string) (providercli.Found, error) { return h.search(id).Locate() }

func (h hostTools) Install(ctx context.Context, id string, progress func(providertool.Event)) (providertool.Result, error) {
	return providertool.Installer{Search: h.search(id), Progress: progress}.Install(ctx)
}

func (h hostTools) Remove(ctx context.Context, id string) (bool, error) {
	return providertool.Installer{Search: h.search(id)}.Remove(ctx)
}

// envValue reads a variable from env, the last entry winning.
func envValue(env []string, name string) string {
	for index := len(env) - 1; index >= 0; index-- {
		key, value, found := strings.Cut(env[index], "=")
		if found && (key == name || runtime.GOOS == "windows" && strings.EqualFold(key, name)) {
			return value
		}
	}
	return ""
}

func terminalSession(stdin io.Reader, stdout io.Writer) func() bool {
	return func() bool {
		in, inFile := stdin.(*os.File)
		out, outFile := stdout.(*os.File)
		return inFile && outFile && term.IsTerminal(int(in.Fd())) && term.IsTerminal(int(out.Fd()))
	}
}

func providerTool(id string) (providercli.Tool, error) {
	tool, ok := providercli.Lookup(id)
	if !ok {
		return tool, fmt.Errorf("Headroom doesn't manage a CLI for %s.", providerLabel(id))
	}
	return tool, nil
}

func sameDirectory(a, b string) bool {
	left, right := filepath.Clean(a), filepath.Clean(b)
	return left == right || runtime.GOOS == "windows" && strings.EqualFold(left, right)
}

func signInLine(tool providercli.Tool) string {
	return "Sign in once: headroom providers login " + tool.ID
}

func (o Options) runInstall(ctx context.Context, c providerCommand) error {
	tool, err := providerTool(c.id)
	if err != nil {
		return err
	}
	if c.progressJSON {
		return o.installWithProgressJSON(ctx, c, tool)
	}
	status := o.Tools.Status(tool.ID)
	if !status.Installable {
		return unsupportedPlatform(tool)
	}
	if c.expectDir != "" && (status.Dir == "" || !sameDirectory(c.expectDir, status.Dir)) {
		return fmt.Errorf("Headroom's copy of %s belongs in %s, not %s.", tool.Command, status.Dir, c.expectDir)
	}
	agreed, err := o.consent(ctx, tool, status.Dir, c.yes)
	if err != nil || !agreed {
		return err
	}
	if err := o.installTool(ctx, tool); err != nil {
		return err
	}
	if _, err := fmt.Fprintln(o.Stdout, signInLine(tool)); err != nil {
		return err
	}
	if found, err := o.Tools.Locate(tool.ID); err == nil && found.Origin == "user" {
		_, err = fmt.Fprintf(o.Stdout, "Headroom uses your own %s at %s first.\n", tool.Command, found.Path)
		return err
	}
	return nil
}

func unsupportedPlatform(tool providercli.Tool) error {
	return fmt.Errorf("%s doesn't publish %s for this computer, so Headroom can't install it.", tool.Publisher, tool.Command)
}

// consent prints the download notice and reports whether to go ahead: always
// with assumeYes, otherwise only after a yes on a terminal.
func (o Options) consent(ctx context.Context, tool providercli.Tool, dir string, assumeYes bool) (bool, error) {
	notice := fmt.Sprintf("Headroom can download %s's official %s (%s), about %d MB, from storage.googleapis.com and keep a private copy in %s. Nothing else on this computer is changed, and %s is not added to your PATH.",
		tool.Publisher, tool.Label, tool.Command, providertool.ApproxBytes(tool)>>20, dir, tool.Command)
	if _, err := fmt.Fprintln(o.Stdout, notice); err != nil || assumeYes {
		return err == nil, err
	}
	if !o.Interactive() {
		return false, errors.New("Re-run with --yes to download it.")
	}
	if err := ctx.Err(); err != nil {
		return false, err
	}
	if _, err := io.WriteString(o.Stdout, "Download it now? [y/N] "); err != nil {
		return false, err
	}
	type lineResult struct {
		line string
		err  error
	}
	ch := make(chan lineResult, 1)
	go func() {
		line, readErr := bufio.NewReader(o.Stdin).ReadString('\n')
		ch <- lineResult{line: line, err: readErr}
	}()
	var answer string
	select {
	case <-ctx.Done():
		return false, ctx.Err()
	case got := <-ch:
		if got.err != nil && !errors.Is(got.err, io.EOF) {
			return false, got.err
		}
		answer = got.line
	}
	switch strings.ToLower(strings.TrimSpace(answer)) {
	case "y", "yes":
		return true, nil
	default:
		return false, nil
	}
}

func (o Options) installTool(ctx context.Context, tool providercli.Tool) error {
	var progress func(providertool.Event)
	line := terminalProgress{w: o.Stdout, tool: tool}
	if o.Interactive() {
		progress = line.report
	}
	result, err := o.Tools.Install(ctx, tool.ID, progress)
	line.finish()
	if err != nil {
		return err
	}
	var summary string
	switch result.Outcome {
	case providertool.OutcomeUpdated:
		summary = fmt.Sprintf("Updated Headroom's copy of %s from %s to %s.", tool.Command, result.Previous, result.Version)
	case providertool.OutcomeCurrent:
		summary = fmt.Sprintf("Headroom's copy of %s is already the latest release (%s).", tool.Command, result.Version)
	default:
		summary = fmt.Sprintf("Installed %s %s in %s.", tool.Command, result.Version, result.Dir)
	}
	if !result.Durable {
		fmt.Fprintf(o.Stderr, "Warning: installed %s, but could not confirm it is safely on disk.\n", tool.Command)
	}
	_, err = fmt.Fprintln(o.Stdout, summary)
	return err
}

func (o Options) runUninstall(ctx context.Context, c providerCommand) error {
	tool, err := providerTool(c.id)
	if err != nil {
		return err
	}
	dir := o.Tools.Status(tool.ID).Dir
	removed, err := o.Tools.Remove(ctx, tool.ID)
	if errors.Is(err, providertool.ErrBusy) {
		return fmt.Errorf("An %s installation is running. Try again when it finishes.", tool.Command)
	}
	summary := fmt.Sprintf("Headroom has no copy of %s.", tool.Command)
	if removed {
		summary = fmt.Sprintf("Removed Headroom's copy of %s from %s.", tool.Command, dir)
	}
	if removed || err == nil {
		if _, writeErr := fmt.Fprintln(o.Stdout, summary); writeErr != nil && err == nil {
			err = writeErr
		}
	}
	return err
}

// toolOffer is what an enable prints or returns once it has succeeded: the
// next step, or why the CLI was not installed.
type toolOffer struct {
	followUp string
	err      error
}

// offerTool installs the provider's CLI before an enable is written, when it
// is missing and the user agrees.
func (o Options) offerTool(ctx context.Context, c providerCommand, tool providercli.Tool) toolOffer {
	status := o.Tools.Status(tool.ID)
	missing := toolOffer{followUp: fmt.Sprintf("%s isn't installed. To install Headroom's copy: headroom providers install %s", tool.Command, tool.ID)}
	switch {
	case status.State != "missing":
		return toolOffer{}
	case !status.Installable:
		_, err := fmt.Fprintln(o.Stdout, unsupportedPlatform(tool).Error())
		return toolOffer{err: err}
	case c.noInstallCLI, !c.installCLI && !o.Interactive():
		return missing
	}
	agreed, err := o.consent(ctx, tool, status.Dir, c.installCLI)
	if err != nil {
		return toolOffer{err: err}
	}
	if !agreed {
		return missing
	}
	if err := o.installTool(ctx, tool); err != nil {
		if ctx.Err() != nil {
			return toolOffer{err: ctx.Err()}
		}
		return toolOffer{err: fmt.Errorf("%s is on, but %s was not installed: %v. Try again with: headroom providers install %s",
			providerLabel(c.id), tool.Command, err, tool.ID)}
	}
	return toolOffer{followUp: signInLine(tool)}
}
