package cli

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
)

func Test_Providers_dispatch_and_help(t *testing.T) {
	options, _, _ := baseOptions(fixtureUsage(t))
	options.Args = []string{"providers", "disable", "muse"}
	if err := Run(t.Context(), options); err == nil || !strings.Contains(err.Error(), "providers is unavailable") {
		t.Fatalf("missing callback: %v", err)
	}
	want := errors.New("fixture command result")
	options.Providers = func(_ context.Context, args []string) error {
		if !slices.Equal(args, []string{"disable", "muse"}) {
			t.Fatalf("callback received %q", args)
		}
		return want
	}
	if err := Run(t.Context(), options); !errors.Is(err, want) {
		t.Fatalf("callback error: %v", err)
	}
	options, _, stderr := baseOptions(fixtureUsage(t))
	options.Args = []string{"--help"}
	if err := Run(t.Context(), options); err != nil {
		t.Fatal(err)
	}
	for _, form := range []string{"providers list", "providers enable", "providers disable"} {
		if !strings.Contains(stderr.String(), form) {
			t.Errorf("help omitted %q", form)
		}
	}
}
