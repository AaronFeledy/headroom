package main

import (
	"context"
	"os"

	"github.com/AaronFeledy/claude-usage-widget/packaging/headroom-manager/accounts"
)

func providersCommand(ctx context.Context, args []string) error {
	return accounts.RunProviders(ctx, accounts.Options{
		Args: args, Env: os.Environ(), Stdin: os.Stdin, Stdout: os.Stdout, Stderr: os.Stderr,
		Service: managedAccountsService{}, Desktop: accountsDesktop{},
	})
}
