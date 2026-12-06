package muse_test

import (
	"context"
	"net/http"
	"testing"

	"github.com/AaronFeledy/claude-usage-widget/server/internal/usage"
)

func Test_Fetch_skips_ambiguous_Firefox_session(t *testing.T) {
	for _, tt := range []struct {
		name, hostValue, domainValue string
		push                         bool
	}{
		{"no fallback", "other-session-value", browserValue, false},
		{"pushed fallback", "other-session-value", browserValue, true},
		{"empty host alongside nonempty domain", "", browserValue, false},
		{"empty domain alongside nonempty host", browserValue, "", false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			site := newSite(t)
			site.signedIn = map[string]bool{browserValue: true, pushedValue: true}
			home := firefoxHome(t,
				cookieRow{host: "muse.ai", name: "hatch_sess", value: tt.hostValue},
				cookieRow{host: ".muse.ai", name: "hatch_sess", value: tt.domainValue},
			)
			provider := newProvider(t, site, providerSetup{home: home, browsers: true})
			if tt.push {
				provider.SetDesktopCookie(pushedValue, "Edge")
			}

			data, err := provider.Fetch(context.Background())

			requests := site.seen()
			wantCheck := usage.AuthChecked{Kind: "browser", Name: "Firefox", Status: "unreadable"}
			if len(data.Auth.Checked) == 0 || data.Auth.Checked[0] != wantCheck {
				t.Errorf("checked=%+v requests=%d", data.Auth.Checked, len(requests))
			}
			if !tt.push {
				if err != nil || data.Auth.State != "signed_out" || len(requests) != 0 {
					t.Fatalf("fetch_failed=%t state=%s requests=%d", err != nil, data.Auth.State, len(requests))
				}
				return
			}
			wantSource := usage.AuthSource{Kind: "desktop", Name: "Edge"}
			if err != nil || data.Error != nil || data.Auth.Source == nil || *data.Auth.Source != wantSource {
				t.Errorf("fetch_failed=%t usage_failed=%t source=%+v", err != nil, data.Error != nil, data.Auth.Source)
			}
			if pages, posts := count(requests, http.MethodGet, "/"), count(requests, http.MethodPost, "/"); pages != 1 || posts != 1 {
				t.Errorf("pages=%d posts=%d, want one of each", pages, posts)
			}
			for _, req := range requests {
				if req.path == "/" && req.cookie != "hatch_sess="+pushedValue {
					t.Errorf("%s of the root did not use the pushed sign-in", req.method)
				}
				if req.path != "/" && req.cookie != "" {
					t.Errorf("non-root request carried a cookie")
				}
			}
		})
	}
}

func Test_Fetch_is_signed_out_when_Firefox_session_value_is_empty(t *testing.T) {
	site := newSite(t)
	home := firefoxHome(t, cookieRow{host: ".muse.ai", name: "hatch_sess"})
	provider := newProvider(t, site, providerSetup{home: home, browsers: true})

	data, err := provider.Fetch(context.Background())

	wantCheck := usage.AuthChecked{Kind: "browser", Name: "Firefox", Status: "signed_out"}
	if err != nil || data.Auth.State != "signed_out" || len(data.Auth.Checked) != 1 || data.Auth.Checked[0] != wantCheck || len(site.seen()) != 0 {
		t.Fatalf("fetch_failed=%t state=%s checked=%+v requests=%d", err != nil, data.Auth.State, data.Auth.Checked, len(site.seen()))
	}
}

func Test_Fetch_uses_Firefox_session_when_second_value_cannot_apply(t *testing.T) {
	for _, tt := range []struct {
		name string
		row  cookieRow
	}{
		{"expired", cookieRow{host: ".muse.ai", name: "hatch_sess", value: "other-session-value", expired: true}},
		{"non-root path", cookieRow{host: ".muse.ai", name: "hatch_sess", value: "other-session-value", path: "/_next"}},
		{"partition key", cookieRow{host: ".muse.ai", name: "hatch_sess", value: "other-session-value", originAttributes: "^partitionKey=%28https%2Cexample.test%29"}},
		{"partitioned attribute", cookieRow{host: ".muse.ai", name: "hatch_sess", value: "other-session-value", partitioned: true}},
		{"first-party isolation", cookieRow{host: ".muse.ai", name: "hatch_sess", value: "other-session-value", originAttributes: "^firstPartyDomain=example.test"}},
		{"first-party isolation in a container", cookieRow{host: ".muse.ai", name: "hatch_sess", value: "other-session-value", originAttributes: "^userContextId=2&firstPartyDomain=example.test"}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			site := newSite(t)
			site.signedIn = map[string]bool{browserValue: true}
			home := firefoxHome(t, cookieRow{host: "muse.ai", name: "hatch_sess", value: browserValue, originAttributes: "^userContextId=2"}, tt.row)
			provider := newProvider(t, site, providerSetup{home: home, browsers: true})

			data, err := provider.Fetch(context.Background())

			want := usage.AuthSource{Kind: "browser", Name: "Firefox"}
			if err != nil || data.Error != nil || data.Auth.Source == nil || *data.Auth.Source != want {
				t.Fatalf("fetch_failed=%t usage_failed=%t source=%+v", err != nil, data.Error != nil, data.Auth.Source)
			}
		})
	}
}
