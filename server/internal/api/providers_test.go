package api_test

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/AaronFeledy/claude-usage-widget/server/accountconfig"
	"github.com/AaronFeledy/claude-usage-widget/server/internal/api"
	"github.com/AaronFeledy/claude-usage-widget/server/internal/poller"
)

const providerDirectory = "/api/v1/providers"
const museEnabled = providerDirectory + "/muse/enabled"

type providerRouteControl struct {
	list []api.Provider
	set  func(api.ProviderRequest) (api.ProviderChange, error)
}

func (c providerRouteControl) Providers(context.Context) []api.Provider { return c.list }
func (c providerRouteControl) SetEnabled(_ context.Context, request api.ProviderRequest) (api.ProviderChange, error) {
	return c.set(request)
}

func Test_ProviderRoutes_directory_and_change_wire_shape(t *testing.T) {
	control := providerRouteControl{list: []api.Provider{
		{ID: "codex", Name: "Codex", Enabled: true},
		{ID: "muse", Name: "Muse", Terms: &api.ProviderTerms{ID: "notice", Text: "read", Links: []api.ProviderTermLink{{Label: "Terms", URL: "https://example.test"}}}},
	}, set: func(request api.ProviderRequest) (api.ProviderChange, error) {
		if request.ID != "muse" || !request.Enabled || request.TermsID != "notice" {
			t.Errorf("typed request = %+v", request)
		}
		return api.ProviderChange{Provider: api.Provider{ID: "muse", Name: "Muse", Enabled: true}, Changed: true, ConfigSaved: "confirmed"}, nil
	}}
	h := api.NewHandler(api.Options{ProviderControl: control})
	get := providerResponse(h, "GET", providerDirectory, "", nil)
	assertStatus(t, get, 200)
	assertJSON(t, get, `{"providers":[{"id":"codex","name":"Codex","enabled":true,"locked_by":null,"terms":null,"cli":null},{"id":"muse","name":"Muse","enabled":false,"locked_by":null,"terms":{"id":"notice","text":"read","links":[{"label":"Terms","url":"https://example.test"}]},"cli":null}]}`)
	put := providerResponse(h, "PUT", museEnabled, `{"enabled":true,"terms_accepted":"notice"}`, nil)
	assertStatus(t, put, 200)
	assertJSON(t, put, `{"provider":{"id":"muse","name":"Muse","enabled":true,"locked_by":null,"terms":null,"cli":null},"changed":true,"config_saved":"confirmed"}`)
}

func Test_ProviderRoutes_directory_reports_the_provider_CLI(t *testing.T) {
	platform, dir, install := "linux_amd64", "/home/u/.local/share/headroom/tools/antigravity/linux_amd64", "headroom providers install antigravity"
	control := providerRouteControl{list: []api.Provider{{ID: "antigravity", Name: "Antigravity", CLI: &api.ProviderCLI{
		Command: "agy", State: "missing", Installable: true, Platform: &platform, InstallDir: &dir, InstallCommand: &install,
	}}}}
	h := api.NewHandler(api.Options{ProviderControl: control})
	get := providerResponse(h, "GET", providerDirectory, "", nil)
	assertStatus(t, get, 200)
	assertJSON(t, get, `{"providers":[{"id":"antigravity","name":"Antigravity","enabled":false,"locked_by":null,"terms":null,"cli":{"command":"agy","state":"missing","version":null,"installable":true,"platform":"linux_amd64","install_dir":"/home/u/.local/share/headroom/tools/antigravity/linux_amd64","install_command":"headroom providers install antigravity"}}]}`)
}

func Test_ProviderRoutes_rejects_invalid_method_media_type_id_or_JSON(t *testing.T) {
	control := providerRouteControl{set: func(api.ProviderRequest) (api.ProviderChange, error) {
		t.Error("invalid request reached the control")
		return api.ProviderChange{}, nil
	}}
	h := api.NewHandler(api.Options{ProviderControl: control})
	for _, tc := range []struct {
		name, method, path, body, code string
		status                         int
	}{
		{"directory method", "PUT", providerDirectory, "", "", 405},
		{"toggle method", "GET", museEnabled, "", "", 405},
		{"content type", "PUT", museEnabled, "", "", 415},
		{"unknown ID", "PUT", providerDirectory + "/Claude%20(Work)/enabled", `{"enabled":false}`, "unknown_provider", 404},
		{"wrong case", "PUT", providerDirectory + "/Muse/enabled", `{"enabled":true}`, "unknown_provider", 404},
		{"missing", "PUT", museEnabled, `{}`, "invalid_request", 400},
		{"null enabled", "PUT", museEnabled, `{"enabled":null}`, "invalid_request", 400},
		{"string enabled", "PUT", museEnabled, `{"enabled":"true"}`, "invalid_request", 400},
		{"unknown field", "PUT", museEnabled, `{"enabled":true,"path":"secret"}`, "invalid_request", 400},
		{"duplicate enabled", "PUT", museEnabled, `{"enabled":true,"enabled":false}`, "invalid_request", 400},
		{"duplicate terms", "PUT", museEnabled, `{"enabled":true,"terms_accepted":"","terms_accepted":"notice"}`, "invalid_request", 400},
		{"null terms", "PUT", museEnabled, `{"enabled":true,"terms_accepted":null}`, "invalid_request", 400},
		{"trailing data", "PUT", museEnabled, `{"enabled":true} false`, "invalid_request", 400},
		{"oversized", "PUT", museEnabled, `{"enabled":true}` + strings.Repeat(" ", 1024), "invalid_request", 400},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rec := providerResponse(h, tc.method, tc.path, tc.body, nil)
			assertStatus(t, rec, tc.status)
			if tc.code != "" {
				assertProviderCode(t, rec, tc.code)
			}
			if tc.status == 405 {
				want := http.MethodPut
				if tc.path == providerDirectory {
					want = http.MethodGet
				}
				if allow := rec.Header().Get("Allow"); allow != want {
					t.Errorf("Allow = %q, want %q", allow, want)
				}
			}
		})
	}
	older := api.NewHandler(api.Options{})
	assertStatus(t, providerResponse(older, "GET", providerDirectory, "", nil), 404)
	assertStatus(t, providerResponse(older, "PUT", museEnabled, `{"enabled":true}`, nil), 404)
}

func Test_ProviderRoutes_maps_refusals_to_409_codes_without_leaking_details(t *testing.T) {
	for _, tc := range []struct {
		err  error
		code string
	}{
		{&accountconfig.TermsRequiredError{Terms: &accountconfig.Terms{ID: "current", Text: "notice"}}, "terms_required"},
		{accountconfig.ErrLockedByEnvironment, "locked_environment"},
		{accountconfig.ErrRestartRequired, "restart_required"},
		{accountconfig.ErrAutomaticResetArmed, "automatic_reset_armed"},
		{accountconfig.ErrAutomaticResetUnverified, "automatic_reset_unverified"},
		{api.ErrProviderUnavailable, "provider_unavailable"},
		{accountconfig.ErrConfigBusy, "config_busy"},
		{accountconfig.ErrConfigUnwritable, "config_unwritable"},
		{accountconfig.ErrUnsupportedProviderLayout, "config_unsupported"},
		{errors.New("private-path"), "config_invalid"},
	} {
		t.Run(tc.code, func(t *testing.T) {
			h := api.NewHandler(api.Options{ProviderControl: providerRouteControl{set: func(api.ProviderRequest) (api.ProviderChange, error) {
				return api.ProviderChange{}, tc.err
			}}})
			rec := providerResponse(h, "PUT", museEnabled, `{"enabled":true}`, nil)
			assertStatus(t, rec, 409)
			assertProviderCode(t, rec, tc.code)
			if strings.Contains(rec.Body.String(), "private-path") {
				t.Fatal("error leaked private details")
			}
			if tc.code == "terms_required" {
				var body struct{ Terms api.ProviderTerms }
				if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil || body.Terms.ID != "current" {
					t.Fatalf("terms response = %+v, %v", body, err)
				}
			}
		})
	}
}

func Test_ProviderRoutes_transport_and_browser_guards_apply_to_both_routes(t *testing.T) {
	control := providerRouteControl{set: func(api.ProviderRequest) (api.ProviderChange, error) { return api.ProviderChange{}, nil }}
	for _, tc := range []struct {
		name, token, bearer, header, value, code string
		tls, ssh                                 bool
		want                                     int
	}{
		{name: "bearer first", token: "test", want: 401},
		{name: "plain", token: "test", bearer: "test", want: 403, code: "tls_required"},
		{name: "TLS", token: "test", bearer: "test", tls: true, want: 200},
		{name: "SSH", token: "test", bearer: "test", ssh: true, want: 200},
		{name: "forwarded header untrusted", token: "test", bearer: "test", header: "X-Forwarded-Proto", value: "https", want: 403, code: "tls_required"},
		{name: "marker header untrusted", token: "test", bearer: "test", header: "Trusted-Provider-Transport", value: "true", want: 403, code: "tls_required"},
		{name: "tokenless", want: 200},
		{name: "Origin even if empty", header: "Origin", want: 403},
		{name: "Sec-Fetch-Site", header: "Sec-Fetch-Site", want: 403},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := api.NewHandler(api.Options{ProviderControl: control, AuthToken: tc.token})
			if tc.ssh {
				h = api.TrustedProviderTransport(h)
			}
			for _, method := range []string{"GET", "PUT"} {
				path, body := providerDirectory, ""
				if method == "PUT" {
					path, body = museEnabled, `{"enabled":true}`
				}
				rec := providerResponse(h, method, path, body, func(req *http.Request) {
					if tc.bearer != "" {
						req.Header.Set("Authorization", "Bearer "+tc.bearer)
					}
					if tc.tls {
						req.TLS = &tls.ConnectionState{}
					}
					if tc.header != "" {
						req.Header.Set(tc.header, tc.value)
					}
				})
				assertStatus(t, rec, tc.want)
				if tc.code != "" {
					assertProviderCode(t, rec, tc.code)
				}
			}
		})
	}
}

func Test_ProviderRoutes_disabled_muse_is_not_advertised_by_health_or_credentials(t *testing.T) {
	cache := newFakeCache(entry("Muse", 0, 0, strPtr("failure")))
	h := api.NewHandler(api.Options{Cache: cache, Poller: cache, Muse: &fakeMuse{}, ProviderNames: []string{"Muse"}, Enablement: poller.New(poller.Options{})})
	health := providerResponse(h, "GET", "/api/v1/health", "", nil)
	assertStatus(t, health, 200)
	assertJSON(t, health, `{"status":"ok","version":"dev","providers":[]}`)
	assertStatus(t, providerResponse(h, "PUT", providerDirectory+"/muse/credentials", `{"cookie":"fixture"}`, nil), 404)
}

func providerResponse(h http.Handler, method, path, body string, setup func(*http.Request)) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	if setup != nil {
		setup(req)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func assertProviderCode(t *testing.T, rec *httptest.ResponseRecorder, want string) {
	t.Helper()
	var body struct{ Error, Code string }
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil || body.Code != want || body.Error == "" {
		t.Fatalf("error response = %s, want code %s", rec.Body.String(), want)
	}
}
