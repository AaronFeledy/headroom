package accountconfig

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
	"time"
	"unicode/utf16"

	"github.com/AaronFeledy/claude-usage-widget/server/internal/config"
	"github.com/AaronFeledy/claude-usage-widget/server/internal/credstore"
	"gopkg.in/yaml.v3"
)

func providerFixture(t *testing.T) Target {
	t.Helper()
	root := t.TempDir()
	env := []string{"HOME", "USERPROFILE", "XDG_CONFIG_HOME", "APPDATA"}
	for i, key := range env {
		t.Setenv(key, root)
		env[i] = key + "=" + root
	}
	return Target{Path: filepath.Join(root, "new", "config.yaml"), Env: env}
}

func writeProviderFixture(t *testing.T, target Target, text string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(target.Path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(target.Path, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
}

func readProviderFixture(t *testing.T, target Target) string {
	t.Helper()
	data, err := os.ReadFile(target.Path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func fixtureProvider(t *testing.T, target Target, id string) Provider {
	t.Helper()
	providers, err := Providers(t.Context(), target)
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range providers {
		if p.ID == id {
			return p
		}
	}
	t.Fatalf("provider %q missing", id)
	return Provider{}
}

func assertNoProviderDir(t *testing.T, target Target) {
	t.Helper()
	if _, err := os.Stat(filepath.Dir(target.Path)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("config directory created (stat error: %v)", err)
	}
}

func Test_ProviderList_missing_file_does_not_create_it(t *testing.T) {
	target := providerFixture(t)
	got, err := Providers(t.Context(), target)
	if err != nil {
		t.Fatal(err)
	}
	var gated []string
	for _, p := range got {
		if p.Terms != nil {
			gated = append(gated, p.ID)
		}
		if p.Enabled != (p.ID != "antigravity" && p.ID != "muse") {
			t.Errorf("%s enabled=%v", p.ID, p.Enabled)
		}
	}
	if len(got) != 8 || !reflect.DeepEqual(gated, []string{"muse"}) {
		t.Fatalf("listed=%d gated=%v", len(got), gated)
	}
	assertNoProviderDir(t, target)
}

func Test_ProviderEdit_terms_and_noop_leave_missing_file_untouched(t *testing.T) {
	target := providerFixture(t)
	for _, id := range []string{"", "stale"} {
		request := ProviderRequest{ID: "muse", Enabled: true, TermsID: id}
		var terms *TermsRequiredError
		if _, err := SetProviderEnabled(t.Context(), target, request); !errors.As(err, &terms) {
			t.Fatalf("missing or stale notice returned %v", err)
		}
		assertNoProviderDir(t, target)
	}
	noop := ProviderRequest{ID: "muse", Apply: func(ProviderEdit) { t.Error("applied true noop") }}
	if edit, err := SetProviderEnabled(t.Context(), target, noop); err != nil || edit.Written {
		t.Fatalf("true noop: %+v, %v", edit, err)
	}
	assertNoProviderDir(t, target)
}

func Test_ProviderEdit_confirmed_muse_enable_and_runtime_only_terms(t *testing.T) {
	target := providerFixture(t)
	terms := fixtureProvider(t, target, "muse").Terms.ID
	on := ProviderRequest{ID: "muse", Enabled: true, TermsID: terms}
	edit, err := SetProviderEnabled(t.Context(), target, on)
	if err != nil || !edit.Written || !edit.Durable {
		t.Fatalf("enable: %+v, %v", edit, err)
	}
	info, err := os.Stat(target.Path)
	if err != nil || runtime.GOOS != "windows" && info.Mode().Perm() != 0o600 {
		t.Fatalf("created config permissions: %v, %v", info, err)
	}
	cfg, err := config.Check([]byte(readProviderFixture(t, target)), target.options())
	if err != nil || !cfg.Providers["muse"].Enabled {
		t.Fatalf("Muse not on in effective config: %v", err)
	}
	on.RuntimeChange, on.TermsID = true, ""
	var required *TermsRequiredError
	if _, err := SetProviderEnabled(t.Context(), target, on); !errors.As(err, &required) {
		t.Fatalf("runtime-only enable waived terms: %v", err)
	}
	on.TermsID = terms
	if edit, err := SetProviderEnabled(t.Context(), target, on); err != nil || edit.Written {
		t.Fatalf("runtime-only enable: %+v, %v", edit, err)
	}
	if _, err := SetProviderEnabled(t.Context(), target, ProviderRequest{ID: "muse"}); err != nil {
		t.Fatal(err)
	}
	var file struct{ Providers map[string]map[string]bool }
	if err := yaml.Unmarshal([]byte(readProviderFixture(t, target)), &file); err != nil {
		t.Fatal(err)
	}
	if enabled, exists := file.Providers["muse"]["enabled"]; !exists || enabled {
		t.Fatal("disable did not set the existing Muse scalar to false")
	}
}

func Test_ProviderEdit_preserves_spelling_comments_and_unknown_data(t *testing.T) {
	target := providerFixture(t)
	const original = "\ufeffunknown: [1, 2]\r\nproviders:\r\n  Cursor:\r\n    enabled: true # note\r\n"
	writeProviderFixture(t, target, original)
	for _, enabled := range []bool{false, true} {
		if _, err := SetProviderEnabled(t.Context(), target, ProviderRequest{ID: "cursor", Enabled: enabled}); err != nil {
			t.Fatal(err)
		}
		want := strings.Replace(original, "true", fmt.Sprint(enabled), 1)
		if got := readProviderFixture(t, target); got != want {
			t.Fatalf("candidate=%q, want %q", got, want)
		}
	}
}

func Test_ProviderEdit_refusals_leave_original_bytes(t *testing.T) {
	for _, tc := range []struct {
		name, data, override, fingerprint string
		want                              error
	}{
		{name: "alias", data: "one: &value true\ntwo: *value\n", want: ErrUnsupportedProviderLayout},
		{name: "anchor", data: "one: &value true\n", want: ErrUnsupportedProviderLayout},
		{name: "merge", data: "providers:\n  <<: {muse: {enabled: false}}\n", want: ErrUnsupportedProviderLayout},
		{name: "second document", data: "{}\n---\n{}\n", want: ErrUnsupportedProviderLayout},
		{name: "duplicate key", data: "other: 1\nother: 2\n", want: ErrUnsupportedProviderLayout},
		{name: "duplicate provider", data: "providers: {Muse: {}, muse: {}}\n", want: ErrUnsupportedProviderLayout},
		{name: "environment", data: "{}", override: "USAGE_PROVIDER_MUSE_ENABLED=false", want: ErrLockedByEnvironment},
		{name: "changed construction", data: "providers: {muse: {browser_credentials: false}}\n", fingerprint: "default", want: ErrRestartRequired},
	} {
		t.Run(tc.name, func(t *testing.T) {
			target := providerFixture(t)
			p := fixtureProvider(t, target, "muse")
			fingerprint := ""
			if tc.fingerprint != "" {
				fingerprint = p.Construction
			}
			writeProviderFixture(t, target, tc.data)
			target.Env = append(target.Env, tc.override)
			request := ProviderRequest{ID: "muse", Enabled: true, TermsID: p.Terms.ID, Construction: fingerprint,
				Apply: func(ProviderEdit) { t.Error("applied rejected edit") }}
			if _, err := SetProviderEnabled(t.Context(), target, request); !errors.Is(err, tc.want) {
				t.Fatalf("error=%v, want %v", err, tc.want)
			}
			if got := readProviderFixture(t, target); got != tc.data {
				t.Fatalf("refusal modified bytes: %q", got)
			}
		})
	}
}

func Test_ProviderEdit_refuses_non_utf8_without_rewriting(t *testing.T) {
	for _, order := range []binary.ByteOrder{binary.LittleEndian, binary.BigEndian} {
		t.Run(order.String(), func(t *testing.T) {
			target := providerFixture(t)
			text := "# private literal\r\nproviders:\r\n  cursor:\r\n    enabled: true\r\n"
			units := utf16.Encode([]rune(text))
			original := make([]byte, 2*(len(units)+1))
			order.PutUint16(original, 0xfeff)
			for i, unit := range units {
				order.PutUint16(original[2*(i+1):], unit)
			}
			writeProviderFixture(t, target, string(original))
			_, err := SetProviderEnabled(t.Context(), target, ProviderRequest{ID: "cursor"})
			if !errors.Is(err, ErrUnsupportedProviderLayout) || strings.Contains(err.Error(), "private literal") {
				t.Fatalf("unsupported encoding error: %v", err)
			}
			if got := readProviderFixture(t, target); got != string(original) {
				t.Fatal("refused edit changed the UTF-16 bytes")
			}
		})
	}
}

func Test_ProviderEdit_claude_toggle_keeps_extra_account_in_released_configs_and_restores_with_cas(t *testing.T) {
	root := filepath.Join("..", "internal", "config", "testdata")
	files, err := filepath.Glob(filepath.Join(root, "config.example.*.yaml"))
	if err != nil || len(files) == 0 {
		t.Fatalf("released fixtures: %v, %v", files, err)
	}
	for _, path := range files {
		t.Run(filepath.Base(path), func(t *testing.T) {
			target := providerFixture(t)
			data, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			writeProviderFixture(t, target, string(data))
			before, err := List(t.Context(), target)
			if err != nil || len(before) != 1 {
				t.Fatalf("original extra account: %v %v", before, err)
			}
			off, err := SetProviderEnabled(t.Context(), target, ProviderRequest{ID: "claude"})
			if err != nil || !off.Written || fixtureProvider(t, target, "claude").Enabled {
				t.Fatalf("disable Claude: %+v, %v", off, err)
			}
			after, err := List(t.Context(), target)
			if err != nil || !reflect.DeepEqual(before, after) {
				t.Fatalf("extra account changed: %v %v", after, err)
			}
			on, err := SetProviderEnabled(t.Context(), target, ProviderRequest{ID: "claude", Enabled: true})
			if err != nil || !bytes.Contains(on.Change.After, []byte("enabled: true")) || !fixtureProvider(t, target, "claude").Enabled {
				t.Fatalf("enable Claude: %+v, %v", on, err)
			}
			if err := Restore(t.Context(), target, off.Change.Before, off.Change.After); !errors.Is(err, ErrConfigChanged) {
				t.Fatalf("stale restore: %v", err)
			}
			if err := Restore(t.Context(), target, on.Change.Before, on.Change.After); err != nil || readProviderFixture(t, target) != string(off.Change.After) {
				t.Fatalf("restore from actual successor: %v", err)
			}
		})
	}
}

func Test_ProviderEdit_lock_wait_times_out_as_busy(t *testing.T) {
	target := providerFixture(t)
	writeProviderFixture(t, target, "{}\n")
	lock, err := credstore.LockFile(t.Context(), target.Path+".lock")
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 40*time.Millisecond)
	defer cancel()
	_, err = SetProviderEnabled(ctx, target, ProviderRequest{ID: "claude", Apply: func(ProviderEdit) {
		t.Error("busy edit was applied")
	}})
	if !errors.Is(err, ErrConfigBusy) || readProviderFixture(t, target) != "{}\n" {
		t.Fatalf("busy edit: %v", err)
	}
}

func Test_ProviderEdit_runtime_only_change_waits_for_the_file_lock_and_rechecks(t *testing.T) {
	for _, id := range []string{"muse", "claude"} {
		t.Run(id, func(t *testing.T) {
			target := providerFixture(t)
			writeProviderFixture(t, target, "providers: {muse: {enabled: true}, claude: {enabled: false}}\n")
			p := fixtureProvider(t, target, id)
			wantErr := ErrRestartRequired
			request := ProviderRequest{ID: id, Enabled: p.Enabled, RuntimeChange: true, Construction: p.Construction,
				Apply: func(ProviderEdit) { t.Error("stale runtime-only change applied") }}
			if p.Terms != nil {
				request.TermsID = p.Terms.ID
			}
			blocked := make(chan struct{})
			if id == "claude" {
				wantErr = ErrAutomaticResetArmed
				request.OffGuard = func(string) error {
					select {
					case <-blocked:
						return ErrAutomaticResetArmed
					default:
						return nil
					}
				}
			}
			const newBytes = "providers: {muse: {enabled: true, browser_credentials: false}, claude: {enabled: false}}\n"
			lock, err := credstore.LockFile(t.Context(), target.Path+".lock")
			if err != nil {
				t.Fatal(err)
			}
			defer func() {
				if lock != nil {
					lock.Close()
				}
			}()
			deadline, cancel := context.WithTimeout(t.Context(), time.Second)
			defer cancel()
			ctx := &providerWaitContext{Context: deadline, waiting: make(chan struct{}, 1)}
			result := make(chan error, 1)
			go func() {
				_, err := SetProviderEnabled(ctx, target, request)
				result <- err
			}()
			select {
			case <-ctx.waiting:
			case err := <-result:
				t.Fatalf("edit returned without waiting: %v", err)
			case <-deadline.Done():
				t.Fatal("edit did not wait for the file lock")
			}
			writeProviderFixture(t, target, newBytes)
			close(blocked)
			if err := lock.Close(); err != nil {
				t.Fatal(err)
			}
			lock = nil
			if err := <-result; !errors.Is(err, wantErr) || readProviderFixture(t, target) != newBytes {
				t.Fatalf("locked recheck: %v, want %v", err, wantErr)
			}
		})
	}
}

type providerWaitContext struct {
	context.Context
	waiting chan struct{}
}

func (c *providerWaitContext) Done() <-chan struct{} {
	select {
	case c.waiting <- struct{}{}:
	default:
	}
	return c.Context.Done()
}

func Test_ProviderEdit_apply_runs_under_the_file_lock(t *testing.T) {
	for _, state := range []string{"confirmed", "unconfirmed", "runtime only", "failed write"} {
		t.Run(state, func(t *testing.T) {
			target := providerFixture(t)
			initial := "providers: {claude: {enabled: true}}\n"
			runtimeOnly := state == "runtime only"
			if runtimeOnly {
				initial = "providers: {claude: {enabled: false}}\n"
			}
			writeProviderFixture(t, target, initial)
			count := 0
			req := ProviderRequest{ID: "claude", RuntimeChange: runtimeOnly, Apply: func(edit ProviderEdit) {
				count++
				if edit.Provider.Enabled || edit.Written == runtimeOnly || edit.Durable != (state == "confirmed") {
					t.Errorf("callback outcome: %+v", edit)
				}
				ctx, cancel := context.WithTimeout(t.Context(), 30*time.Millisecond)
				defer cancel()
				_, err := SetProviderEnabled(ctx, target, ProviderRequest{ID: "cursor"})
				if !errors.Is(err, ErrConfigBusy) {
					t.Errorf("another edit committed before Apply returned: %v", err)
				}
			}}
			writer := func(ctx context.Context, path string, mode os.FileMode, mutate credstore.Mutator, apply func(bool, bool)) (bool, error) {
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
			edit, err := setProviderEnabled(t.Context(), target, req, writer)
			if state == "failed write" {
				if !errors.Is(err, ErrConfigUnwritable) || count != 0 || readProviderFixture(t, target) != initial {
					t.Fatalf("failed replacement: callbacks=%d err=%v", count, err)
				}
				return
			}
			if err != nil || count != 1 || edit.Written == runtimeOnly || edit.Durable != (state == "confirmed") {
				t.Fatalf("edit=%+v callbacks=%d err=%v", edit, count, err)
			}
			if _, err := SetProviderEnabled(t.Context(), target, ProviderRequest{ID: "cursor"}); err != nil {
				t.Fatalf("second edit after Apply: %v", err)
			}
		})
	}
}

func Test_ProviderEdit_read_only_directory_refuses_a_write(t *testing.T) {
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("requires Unix directory permissions and non-root")
	}
	target := providerFixture(t)
	writeProviderFixture(t, target, "{}\n")
	dir := filepath.Dir(target.Path)
	if err := os.Chmod(dir, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := os.Chmod(dir, 0o700); err != nil {
			t.Error(err)
		}
	})
	if _, err := SetProviderEnabled(t.Context(), target, ProviderRequest{ID: "claude"}); !errors.Is(err, ErrConfigUnwritable) ||
		readProviderFixture(t, target) != "{}\n" {
		t.Fatalf("unwritable edit: %v", err)
	}
}

func Test_ProviderGuard_checks_only_disabling_claude_and_codex(t *testing.T) {
	target := providerFixture(t)
	writeProviderFixture(t, target, "{}\n")
	dir := config.ResetAutomationDirectory(runtime.GOOS, target.Env)
	state := Target{Path: filepath.Join(dir, "authorizations.json")}
	now := time.Now().UTC()
	armed := fmt.Sprintf(`{"version":1,"providers":{"claude":{"armed_at":%q,"window_ends_at":%q,"kinds":["weekly"],"account_fingerprint":%q}}}`,
		now.Format(time.RFC3339), now.Add(time.Hour).Format(time.RFC3339), strings.Repeat("a", 64))
	requested := fmt.Sprintf(`{"version":1,"providers":{"claude":{"last_event":{"at":%q,"event":"requested"}}}}`, now.Format(time.RFC3339))
	guard := AutomaticResetGuard(target.Env)
	if err := guard("claude"); err != nil {
		t.Fatalf("missing store: %v", err)
	}
	if err := AutomaticResetGuard(nil)("claude"); err != nil {
		t.Fatalf("unresolved store: %v", err)
	}
	for _, tc := range []struct {
		data string
		err  error
	}{{armed, ErrAutomaticResetArmed}, {requested, ErrAutomaticResetArmed}, {"{", ErrAutomaticResetUnverified}} {
		writeProviderFixture(t, state, tc.data)
		req := ProviderRequest{ID: "claude", OffGuard: guard}
		if _, err := SetProviderEnabled(t.Context(), target, req); !errors.Is(err, tc.err) ||
			readProviderFixture(t, target) != "{}\n" || readProviderFixture(t, state) != tc.data {
			t.Fatalf("guard refusal: got %v, want %v with unchanged bytes", err, tc.err)
		}
	}
	guard = func(id string) error { t.Errorf("unexpected off guard for %s", id); return nil }
	for _, req := range []ProviderRequest{{ID: "claude", Enabled: true, OffGuard: guard}, {ID: "cursor", OffGuard: guard}} {
		if _, err := SetProviderEnabled(t.Context(), target, req); err != nil {
			t.Fatal(err)
		}
	}
}
