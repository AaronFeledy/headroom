package muse_test

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"github.com/AaronFeledy/claude-usage-widget/server/internal/usage"
)

func Test_Fetch_discovers_action_from_chunks_and_sends_only_hatch_sess(t *testing.T) {
	// Given
	site := newSite(t)
	site.signedIn = map[string]bool{browserValue: true}
	home := firefoxHome(t,
		cookieRow{host: "muse.ai", name: "hatch_sess", value: "short-host-value"},
		cookieRow{host: ".muse.ai", name: "hatch_sess", value: browserValue},
		cookieRow{host: ".muse.ai", name: "other_session", value: "must-not-be-sent"},
		cookieRow{host: "auth.muse.ai", name: "hatch_sess", value: "subdomain-value"},
		cookieRow{host: "evilmuse.ai", name: "hatch_sess", value: "lookalike-value"},
	)
	provider := newProvider(t, site, providerSetup{home: home, browsers: true})

	// When
	data, err := provider.Fetch(context.Background())

	// Then
	if err != nil || data.Error != nil || data.Auth.State != "signed_in" || data.Auth.Source == nil || *data.Auth.Source != (usage.AuthSource{Kind: "browser", Name: "Firefox"}) {
		t.Fatalf("err=%v error=%v auth=%+v", err, data.Error, data.Auth)
	}
	requests := site.seen()
	for _, request := range requests {
		switch {
		case strings.HasPrefix(request.path, "/_next/"):
			if request.cookie != "" {
				t.Fatalf("chunk %s carried a Cookie header", request.path)
			}
		case request.cookie != "hatch_sess="+browserValue:
			t.Fatalf("%s %s sent a Cookie header other than the muse.ai hatch_sess", request.method, request.path)
		}
	}
	if count(requests, http.MethodGet, "/_next/static/chunks/loader-1.js") != 1 || count(requests, http.MethodGet, "/_next/static/chunks/settings-9.js") != 1 {
		t.Fatalf("chunk requests = %d", len(requests))
	}
	post := requests[len(requests)-1]
	want := map[string]string{
		"Next-Action": firstActionID, "Accept": "text/x-component", "Origin": site.server.URL,
		"Sec-Fetch-Site": "same-origin", "Sec-Fetch-Mode": "cors", "Sec-Fetch-Dest": "empty",
		"Content-Type": "text/plain;charset=UTF-8",
	}
	for name, value := range want {
		if got := post.header.Get(name); got != value {
			t.Fatalf("POST %s = %q, want %q", name, got, value)
		}
	}
	if post.method != http.MethodPost || post.body != `[{"includeAgreement":false}]` || !strings.HasPrefix(post.header.Get("User-Agent"), "Mozilla/5.0") {
		t.Fatalf("action is POST=%v, body length=%d, browser user-agent=%v",
			post.method == http.MethodPost, len(post.body), strings.HasPrefix(post.header.Get("User-Agent"), "Mozilla/5.0"))
	}
}

func Test_Fetch_reuses_action_ID_without_rediscovery(t *testing.T) {
	// Given
	site := newSite(t)
	site.signedIn = map[string]bool{pushedValue: true}
	provider := newProvider(t, site, providerSetup{})
	provider.SetDesktopCookie(pushedValue, "")
	if _, err := provider.Fetch(context.Background()); err != nil {
		t.Fatal(err)
	}
	site.reset()

	// When
	data, err := provider.Fetch(context.Background())

	// Then
	requests := site.seen()
	if err != nil || data.Error != nil || len(requests) != 1 || requests[0].method != http.MethodPost {
		t.Fatalf("err=%v error=%v requests=%d", err, data.Error, len(requests))
	}
}

func Test_Fetch_unknown_action_ID_rediscovers_once_and_retries_once(t *testing.T) {
	for _, status := range []int{http.StatusConflict, http.StatusNotFound, http.StatusBadRequest} {
		t.Run(http.StatusText(status), func(t *testing.T) {
			// Given
			site := newSite(t)
			site.signedIn = map[string]bool{pushedValue: true}
			provider := newProvider(t, site, providerSetup{})
			provider.SetDesktopCookie(pushedValue, "")
			if data, err := provider.Fetch(context.Background()); err != nil || data.Error != nil {
				t.Fatalf("first fetch err=%v error=%v", err, data.Error)
			}
			site.reset()
			site.chunkID, site.acceptedID, site.staleStatus = secondActionID, secondActionID, status

			// When
			data, err := provider.Fetch(context.Background())

			// Then
			requests := site.seen()
			if err != nil || data.Error != nil || count(requests, http.MethodGet, "/") != 1 || count(requests, http.MethodPost, "/") != 2 {
				t.Fatalf("err=%v error=%v pages=%d posts=%d", err, data.Error, count(requests, http.MethodGet, "/"), count(requests, http.MethodPost, "/"))
			}
			if got := requests[len(requests)-1].header.Get("Next-Action"); got != secondActionID {
				t.Fatalf("retry Next-Action = %q", got)
			}
		})
	}
}

func Test_Fetch_reports_site_change_when_rediscovered_ID_is_also_unknown(t *testing.T) {
	// Given
	site := newSite(t)
	site.signedIn = map[string]bool{pushedValue: true}
	provider := newProvider(t, site, providerSetup{})
	provider.SetDesktopCookie(pushedValue, "")
	if _, err := provider.Fetch(context.Background()); err != nil {
		t.Fatal(err)
	}
	site.reset()
	site.acceptedID = secondActionID

	// When
	data, err := provider.Fetch(context.Background())

	// Then
	requests := site.seen()
	if err != nil || data.Error == nil {
		t.Fatalf("err=%v error=%v", err, data.Error)
	}
	if count(requests, http.MethodGet, "/") != 1 || count(requests, http.MethodPost, "/") != 2 {
		t.Fatalf("pages=%d posts=%d", count(requests, http.MethodGet, "/"), count(requests, http.MethodPost, "/"))
	}
	if data.Auth.State != "signed_in" || data.FetchFailure == nil || data.FetchFailure.Kind != usage.FailureOther || data.FetchFailure.HTTPStatus != http.StatusConflict || data.CredentialEpoch == nil {
		t.Fatalf("auth=%s failure=%+v", data.Auth.State, data.FetchFailure)
	}
}

func Test_Fetch_stores_action_ID_only_after_usage_parses(t *testing.T) {
	// Given
	site := newSite(t)
	site.signedIn = map[string]bool{pushedValue: true}
	site.reply = "0:{\"a\":\"$@1\"}\n1:{\"success\":false}\n"
	provider := newProvider(t, site, providerSetup{})
	provider.SetDesktopCookie(pushedValue, "")
	if data, _ := provider.Fetch(context.Background()); data.Error == nil || data.FetchFailure == nil || !data.FetchFailure.Responded {
		t.Fatalf("unparsed reply error=%v failure=%+v", data.Error, data.FetchFailure)
	}
	site.reset()

	// When
	if _, err := provider.Fetch(context.Background()); err != nil {
		t.Fatal(err)
	}

	// Then
	if pages := count(site.seen(), http.MethodGet, "/"); pages != 1 {
		t.Fatalf("pages = %d, want a new discovery", pages)
	}
}
