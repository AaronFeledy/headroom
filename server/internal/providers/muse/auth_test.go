package muse_test

import (
	"context"
	"database/sql"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/AaronFeledy/claude-usage-widget/server/internal/usage"
)

func refuse(status int, location string) func(http.ResponseWriter, string) bool {
	return func(w http.ResponseWriter, value string) bool {
		if value != browserValue {
			return false
		}
		if location != "" {
			w.Header().Set("Location", location)
		}
		w.WriteHeader(status)
		return true
	}
}

func Test_Fetch_refused_cookie_moves_to_next_candidate(t *testing.T) {
	loggedOut := func(w http.ResponseWriter, value string) bool {
		if value != browserValue {
			return false
		}
		w.Header().Set("X-Matched-Path", "/oidc/logged-out")
		_, _ = w.Write([]byte("<html>signed out</html>"))
		return true
	}
	for _, tt := range []struct {
		name         string
		page, action func(http.ResponseWriter, string) bool
	}{
		{name: "page 401", page: refuse(http.StatusUnauthorized, "")},
		{name: "page 403", page: refuse(http.StatusForbidden, "")},
		{name: "page redirect to sign-in", page: refuse(http.StatusTemporaryRedirect, "https://auth.muse.ai/aymh/start")},
		{name: "page logged out", page: loggedOut},
		{name: "action 401", action: refuse(http.StatusUnauthorized, "")},
		{name: "action 403", action: refuse(http.StatusForbidden, "")},
		{name: "action redirect to sign-in", action: refuse(http.StatusSeeOther, "https://auth.muse.ai/aymh/start")},
	} {
		t.Run(tt.name, func(t *testing.T) {
			// Given
			site := newSite(t)
			site.signedIn = map[string]bool{browserValue: true, pushedValue: true}
			site.page, site.action = tt.page, tt.action
			provider := newProvider(t, site, providerSetup{home: firefoxHome(t, cookieRow{host: ".muse.ai", name: "hatch_sess", value: browserValue}), browsers: true})
			provider.SetDesktopCookie(pushedValue, "Chrome")

			// When
			data, err := provider.Fetch(context.Background())

			// Then
			if err != nil || data.Error != nil || data.Auth.Source == nil || *data.Auth.Source != (usage.AuthSource{Kind: "desktop", Name: "Chrome"}) {
				t.Fatalf("err=%v error=%v auth=%+v", err, data.Error, data.Auth)
			}
			want := []usage.AuthChecked{{Kind: "browser", Name: "Firefox", Status: "expired"}, {Kind: "desktop", Name: "Chrome", Status: "signed_in"}}
			if !slices.Equal(data.Auth.Checked, want) {
				t.Fatalf("checked = %+v", data.Auth.Checked)
			}
			site.reset()
			if _, err := provider.Fetch(context.Background()); err != nil {
				t.Fatal(err)
			}
			for _, request := range site.seen() {
				if request.cookie == "hatch_sess="+browserValue {
					t.Fatal("refused cookie was sent again")
				}
			}
		})
	}
}

func Test_Fetch_refused_last_candidate_is_expired(t *testing.T) {
	// Given
	site := newSite(t)
	provider := newProvider(t, site, providerSetup{})
	provider.SetDesktopCookie(pushedValue, "")

	// When
	data, err := provider.Fetch(context.Background())

	// Then
	auth := data.Auth
	if err != nil || auth.State != "expired" || auth.Source == nil || auth.Source.Kind != "desktop" || !data.NeedsReauth || data.Error == nil {
		t.Fatalf("err=%v auth=%+v error=%v", err, auth, data.Error)
	}
	if auth.SignInCommand != nil || auth.SignInURL == nil || *auth.SignInURL != "https://muse.ai" || !auth.AcceptsBrowserCredentials {
		t.Fatalf("sign-in guidance = %+v", auth)
	}
	if data.FetchFailure == nil || data.FetchFailure.Kind != usage.FailureAuth || data.FetchFailure.HTTPStatus != http.StatusUnauthorized || data.CredentialEpoch != nil {
		t.Fatalf("failure = %+v", data.FetchFailure)
	}
}

func Test_Fetch_sends_a_refused_cookie_only_once_when_two_sources_have_it(t *testing.T) {
	// Given
	site := newSite(t)
	site.signedIn = map[string]bool{browserValue: true}
	site.action = refuse(http.StatusUnauthorized, "")
	provider := newProvider(t, site, providerSetup{home: firefoxHome(t, cookieRow{host: ".muse.ai", name: "hatch_sess", value: browserValue}), browsers: true})
	provider.SetDesktopCookie(browserValue, "Chrome")

	// When
	data, err := provider.Fetch(context.Background())

	// Then
	posts := 0
	for _, request := range site.seen() {
		if request.method == http.MethodPost && request.path == "/" && request.cookie == "hatch_sess="+browserValue {
			posts++
		}
	}
	if posts != 1 {
		t.Fatalf("action POSTs with the refused cookie = %d, want 1", posts)
	}
	want := []usage.AuthChecked{{Kind: "browser", Name: "Firefox", Status: "expired"}, {Kind: "desktop", Name: "Chrome", Status: "expired"}}
	if err != nil || data.Auth.State != "expired" || !slices.Equal(data.Auth.Checked, want) {
		t.Fatalf("err=%v auth=%+v, want both sources expired", err, data.Auth)
	}
}

func Test_Fetch_without_cookie_is_signed_out_and_sends_nothing(t *testing.T) {
	// Given
	site := newSite(t)
	provider := newProvider(t, site, providerSetup{home: firefoxHome(t), browsers: true})

	// When
	data, err := provider.Fetch(context.Background())

	// Then
	auth := data.Auth
	if err != nil || auth.State != "signed_out" || auth.Source != nil || auth.SignInURL == nil || *auth.SignInURL != "https://muse.ai" || auth.SignInCommand != nil || !auth.AcceptsBrowserCredentials {
		t.Fatalf("err=%v auth=%+v", err, auth)
	}
	if !slices.Equal(auth.Checked, []usage.AuthChecked{{Kind: "browser", Name: "Firefox", Status: "signed_out"}}) || len(site.seen()) != 0 {
		t.Fatalf("checked=%+v requests=%d", auth.Checked, len(site.seen()))
	}
}

func Test_Fetch_preserves_account_evidence_after_twelve_signed_out_profiles(t *testing.T) {
	// Given
	home := firefoxHome(t)
	firefox := filepath.Join(home, ".mozilla", "firefox")
	emptyCookies, err := os.ReadFile(filepath.Join(firefox, "default", "cookies.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	for index := range 11 {
		profile := filepath.Join(firefox, fmt.Sprintf("signed-out-%d", index))
		if err := os.MkdirAll(profile, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(profile, "cookies.sqlite"), emptyCookies, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	chrome := filepath.Join(home, ".config", "google-chrome", "Default")
	if err := os.MkdirAll(chrome, 0o700); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", filepath.Join(chrome, "Cookies"))
	if err != nil {
		t.Fatal(err)
	}
	_, fixtureErr := db.Exec(`
		CREATE TABLE cookies(host_key TEXT,name TEXT,encrypted_value BLOB,expires_utc INTEGER);
		INSERT INTO cookies VALUES('.muse.ai','hatch_sess',x'763230',0);
	`)
	closeErr := db.Close()
	if fixtureErr != nil || closeErr != nil {
		t.Fatalf("Chrome fixture: write=%v close=%v", fixtureErr, closeErr)
	}
	provider := newProvider(t, newSite(t), providerSetup{home: home, browsers: true})

	// When
	data, err := provider.Fetch(context.Background())

	// Then
	if err != nil || data.Auth.State != "signed_out" || !data.AccountEvidence() {
		t.Fatalf("err=%v auth=%+v, want signed out with account evidence", err, data.Auth)
	}
}

func Test_Fetch_rate_limits_and_server_errors_keep_the_sign_in(t *testing.T) {
	status := func(code int) func(http.ResponseWriter, string) bool {
		return func(w http.ResponseWriter, _ string) bool {
			w.WriteHeader(code)
			return true
		}
	}
	for _, tt := range []struct {
		name         string
		page, action func(http.ResponseWriter, string) bool
		code         int
		kind         usage.FailureKind
	}{
		{name: "page 429", page: status(http.StatusTooManyRequests), code: http.StatusTooManyRequests, kind: usage.FailureRateLimited},
		{name: "page 503", page: status(http.StatusServiceUnavailable), code: http.StatusServiceUnavailable, kind: usage.FailureTransient},
		{name: "action 429", action: status(http.StatusTooManyRequests), code: http.StatusTooManyRequests, kind: usage.FailureRateLimited},
		{name: "action 500", action: status(http.StatusInternalServerError), code: http.StatusInternalServerError, kind: usage.FailureTransient},
	} {
		t.Run(tt.name, func(t *testing.T) {
			// Given
			site := newSite(t)
			site.signedIn = map[string]bool{pushedValue: true}
			site.page, site.action = tt.page, tt.action
			provider := newProvider(t, site, providerSetup{})
			provider.SetDesktopCookie(pushedValue, "")

			// When
			data, err := provider.Fetch(context.Background())

			// Then
			if err != nil || data.Error == nil || data.Auth.State != "signed_in" || data.NeedsReauth || data.CredentialEpoch == nil {
				t.Fatalf("err=%v error=%v auth=%s", err, data.Error, data.Auth.State)
			}
			if data.FetchFailure == nil || data.FetchFailure.Kind != tt.kind || data.FetchFailure.HTTPStatus != tt.code {
				t.Fatalf("failure = %+v", data.FetchFailure)
			}
		})
	}
}
