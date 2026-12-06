package accountconfig

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/AaronFeledy/claude-usage-widget/server/internal/credstore"
)

func outcomeWriter(state string) fileWriter {
	return func(ctx context.Context, path string, mode os.FileMode, mutate credstore.Mutator, apply func(bool, bool)) (bool, error) {
		switch state {
		case "failed write":
			return false, os.ErrPermission
		case "unconfirmed":
			written, err := credstore.UpdateFileOutcome(ctx, path, mode, mutate, func(written, _ bool) { apply(written, false) })
			return written, errors.Join(err, credstore.ErrDurabilityUnconfirmed)
		default:
			return credstore.UpdateFileOutcome(ctx, path, mode, mutate, apply)
		}
	}
}

func Test_AccountEdits_report_confirmed_unconfirmed_and_failed_writes(t *testing.T) {
	const existing = "providers:\n  claude:\n    accounts:\n      - id: work\n        label: Work\n        config_dir: ~/.claude-work\n"

	for _, op := range []string{"add", "update", "remove", "restore"} {
		for _, state := range []string{"confirmed", "unconfirmed", "failed write"} {
			t.Run(op+"/"+state, func(t *testing.T) {
				target := providerFixture(t)
				initial := existing
				if op == "add" {
					initial = "{}\n"
				}
				writeProviderFixture(t, target, initial)
				writer := outcomeWriter(state)

				if op == "restore" {
					previous := []byte("# restored\n")
					durable, err := restoreConfig(t.Context(), target, previous, []byte(initial), writer)
					if state == "failed write" {
						if !errors.Is(err, os.ErrPermission) || durable || readProviderFixture(t, target) != initial {
							t.Fatalf("failed restore: durable=%v err=%v", durable, err)
						}
						return
					}
					if err != nil || durable != (state == "confirmed") || readProviderFixture(t, target) != string(previous) {
						t.Fatalf("restore: durable=%v err=%v body=%q", durable, err, readProviderFixture(t, target))
					}
					return
				}

				var (
					change Change
					err    error
				)
				switch op {
				case "add":
					change, err = updateAccount(t.Context(), target, Account{ID: "work", ConfigDir: "~/.claude-work", Enabled: true}, "", writer)
				case "update":
					label := "Team"
					change, err = updateAccountFields(t.Context(), target, "work", AccountChanges{Label: &label}, writer)
				case "remove":
					change, err = updateAccount(t.Context(), target, Account{}, "work", writer)
				}
				if state == "failed write" {
					if !errors.Is(err, os.ErrPermission) || change.Durable || change.Path != "" || readProviderFixture(t, target) != initial {
						t.Fatalf("failed %s: change=%+v err=%v", op, change, err)
					}
					return
				}
				if err != nil || change.Durable != (state == "confirmed") {
					t.Fatalf("%s: change=%+v err=%v", op, change, err)
				}
				if !bytes.Equal(change.Before, []byte(initial)) || !bytes.Equal(change.After, []byte(readProviderFixture(t, target))) {
					t.Fatalf("%s: recorded bytes mismatch on disk", op)
				}
			})
		}
	}
}

func Test_Restore_after_Add_on_missing_file_writes_empty_config(t *testing.T) {
	for _, state := range []string{"confirmed", "unconfirmed"} {
		t.Run(state, func(t *testing.T) {
			target := providerFixture(t)
			target.Path = filepath.Join(filepath.Dir(target.Path), "missing", "config.yaml")
			writer := outcomeWriter(state)

			change, err := updateAccount(t.Context(), target, Account{ID: "work", ConfigDir: "~/.claude-work", Enabled: true}, "", writer)
			if err != nil || change.Before != nil || change.Durable != (state == "confirmed") {
				t.Fatalf("add missing: change=%+v err=%v", change, err)
			}
			durable, err := restoreConfig(t.Context(), target, change.Before, change.After, writer)
			if err != nil || durable != (state == "confirmed") {
				t.Fatalf("restore missing: durable=%v err=%v", durable, err)
			}
			if got := readProviderFixture(t, target); got != "" {
				t.Fatalf("restored missing file = %q, want empty", got)
			}
			if accounts, err := List(t.Context(), target); err != nil || len(accounts) != 0 {
				t.Fatalf("List after restore: accounts=%+v err=%v", accounts, err)
			}
			if _, err := Providers(t.Context(), target); err != nil {
				t.Fatalf("Providers after restore: %v", err)
			}
		})
	}
}
