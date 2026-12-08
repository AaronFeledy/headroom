package accounts

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"path/filepath"
	"slices"
	"strings"
)

const providerUsage = `Usage: headroom providers list [--config PATH]
       headroom providers enable <id> [--accept-terms] [--install-cli | --no-install-cli] [--config PATH]
       headroom providers disable <id> [--config PATH]
       headroom providers install <id> [--yes]
       headroom providers uninstall <id>
       headroom providers login <id>
`

type providerCommand struct {
	action, id, config       string
	acceptTerms              bool
	installCLI, noInstallCLI bool
	yes, progressJSON        bool
	expectDir                string
}

// providerFlagActions lists the commands that accept each flag.
var providerFlagActions = map[string][]string{
	"config":         {"list", "enable", "disable"},
	"accept-terms":   {"enable"},
	"install-cli":    {"enable"},
	"no-install-cli": {"enable"},
	"yes":            {"install"},
	"progress-json":  {"install"},
	"expect-dir":     {"install"},
}

func providerFlagError(name, action string) error {
	actions := providerFlagActions[name]
	if slices.Contains(actions, action) {
		return nil
	}
	owners := actions[0]
	if last := len(actions) - 1; last > 0 {
		owners = strings.Join(actions[:last], ", ") + ", and " + actions[last]
	}
	return fmt.Errorf("--%s is only supported by providers %s", name, owners)
}

func parseProviders(args []string) (providerCommand, error) {
	var c providerCommand
	set := flag.NewFlagSet("providers", flag.ContinueOnError)
	set.SetOutput(io.Discard)
	set.StringVar(&c.config, "config", "", "server config path")
	set.BoolVar(&c.acceptTerms, "accept-terms", false, "accept the provider's terms notice")
	set.BoolVar(&c.installCLI, "install-cli", false, "install the provider's CLI if it is missing")
	set.BoolVar(&c.noInstallCLI, "no-install-cli", false, "never install the provider's CLI")
	set.BoolVar(&c.yes, "yes", false, "download without asking")
	set.BoolVar(&c.progressJSON, "progress-json", false, "report progress as JSON lines")
	set.StringVar(&c.expectDir, "expect-dir", "", "the folder the caller expects the copy in")
	var positional []string
	for len(args) > 0 {
		if err := set.Parse(args); err != nil {
			return c, err
		}
		args = set.Args()
		if len(args) > 0 {
			positional, args = append(positional, args[0]), args[1:]
		}
	}
	if len(positional) == 0 {
		return c, flag.ErrHelp
	}
	c.action = positional[0]
	passed := map[string]bool{}
	var flagErr error
	set.Visit(func(f *flag.Flag) {
		passed[f.Name] = true
		if flagErr == nil {
			flagErr = providerFlagError(f.Name, c.action)
		}
	})
	if flagErr != nil {
		return c, flagErr
	}
	switch c.action {
	case "list":
		if len(positional) != 1 {
			return c, errors.New("usage: headroom providers list [--config PATH]")
		}
	case "enable", "disable":
		if len(positional) != 2 {
			return c, errors.New("usage: headroom providers enable|disable <id> [options]")
		}
		c.id = positional[1]
	case "install", "uninstall", "login":
		if len(positional) != 2 {
			return c, fmt.Errorf("usage: headroom providers %s <id>", c.action)
		}
		c.id = positional[1]
	default:
		return c, errors.New("unknown providers command; use list, enable, disable, install, uninstall, or login")
	}
	switch {
	case passed["install-cli"] && passed["no-install-cli"]:
		return c, errors.New("--install-cli and --no-install-cli cannot be combined")
	case c.progressJSON && !c.yes:
		return c, errors.New("--progress-json requires --yes")
	case passed["expect-dir"] && !filepath.IsAbs(c.expectDir):
		return c, errors.New("--expect-dir must be an absolute path")
	}
	return c, nil
}
