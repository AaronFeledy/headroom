package accounts

import (
	"errors"
	"flag"
	"io"
)

const providerUsage = `Usage: headroom providers list [--config PATH]
       headroom providers enable <id> [--accept-terms] [--config PATH]
       headroom providers disable <id> [--config PATH]
`

type providerCommand struct {
	action, id, config string
	acceptTerms        bool
}

func parseProviders(args []string) (providerCommand, error) {
	var c providerCommand
	set := flag.NewFlagSet("providers", flag.ContinueOnError)
	set.SetOutput(io.Discard)
	set.StringVar(&c.config, "config", "", "server config path")
	set.BoolVar(&c.acceptTerms, "accept-terms", false, "accept the provider's terms notice")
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
	var passedAcceptTerms bool
	set.Visit(func(f *flag.Flag) { passedAcceptTerms = passedAcceptTerms || f.Name == "accept-terms" })
	if c.action != "enable" && passedAcceptTerms {
		return c, errors.New("--accept-terms is only supported by providers enable")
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
	default:
		return c, errors.New("unknown providers command; use list, enable, or disable")
	}
	return c, nil
}
