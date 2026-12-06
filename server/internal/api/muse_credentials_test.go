package api_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/AaronFeledy/claude-usage-widget/server/internal/api"
)

type fakeMuse struct {
	value, sourceName string
	calls             int
}

func (m *fakeMuse) SetDesktopCookie(value, sourceName string) {
	m.value, m.sourceName = value, sourceName
	m.calls++
}

func Test_MuseCredentials_accepts_bare_value_or_pair_and_refetches_once(t *testing.T) {
	for _, tt := range []struct{ name, body, source string }{
		{"bare value", `{"cookie":"opaque.Value-1~"}`, ""},
		{"cookie pair", `{"cookie":"hatch_sess=opaque.Value-1~","source_name":"Firefox"}`, "Firefox"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			// Given
			cache := newFakeCache(entry("Muse", 0, 28, nil))
			muse := &fakeMuse{}
			handler := api.NewHandler(api.Options{Cache: cache, Muse: muse, Poller: cache, ProviderNames: []string{"Muse"}})
			rec := httptest.NewRecorder()
			req := httptest.NewRequest(http.MethodPut, "/api/v1/providers/muse/credentials", strings.NewReader(tt.body))

			// When
			handler.ServeHTTP(rec, req)

			// Then
			if rec.Code != http.StatusOK {
				t.Fatalf("status=%d want=%d body_len=%d", rec.Code, http.StatusOK, rec.Body.Len())
			}
			var response struct {
				Provider  string `json:"provider"`
				Refetched bool   `json:"refetched"`
				Usage     struct {
					ProviderName string `json:"provider_name"`
				} `json:"usage"`
			}
			if err := json.Unmarshal(rec.Body.Bytes(), &response); err != nil || response.Provider != "Muse" || !response.Refetched || response.Usage.ProviderName != "Muse" {
				t.Fatalf("status=%d body_len=%d decoded=%t provider_match=%t refetched=%t usage_provider_match=%t", rec.Code, rec.Body.Len(), err == nil, response.Provider == "Muse", response.Refetched, response.Usage.ProviderName == "Muse")
			}
			if muse.value != "opaque.Value-1~" || muse.sourceName != tt.source || cache.refetches != 1 {
				t.Fatalf("setter value_match=%t source_match=%t refetches=%d", muse.value == "opaque.Value-1~", muse.sourceName == tt.source, cache.refetches)
			}
			if strings.Contains(rec.Body.String(), "opaque.Value") {
				t.Fatal("response echoed the cookie")
			}
		})
	}
}

func Test_MuseCredentials_rejects_values_that_could_add_cookies_or_other_credentials(t *testing.T) {
	for _, tt := range []struct{ name, body string }{
		{"access token", `{"access_token":"token"}`},
		{"second cookie", `{"cookie":"hatch_sess=a; other=b"}`},
		{"comma", `{"cookie":"a,b"}`},
		{"empty pair", `{"cookie":"hatch_sess="}`},
		{"control character", `{"cookie":"a\u0007b"}`},
		{"too long", `{"cookie":"` + strings.Repeat("x", 4097) + `"}`},
		{"unknown field", `{"cookie":"a","extra":1}`},
	} {
		t.Run(tt.name, func(t *testing.T) {
			// Given
			cache := newFakeCache(entry("Muse", 0, 28, nil))
			muse := &fakeMuse{}
			handler := api.NewHandler(api.Options{Cache: cache, Muse: muse, Poller: cache, ProviderNames: []string{"Muse"}})
			rec := httptest.NewRecorder()
			req := httptest.NewRequest(http.MethodPut, "/api/v1/providers/muse/credentials", strings.NewReader(tt.body))

			// When
			handler.ServeHTTP(rec, req)

			// Then
			if rec.Code != http.StatusBadRequest {
				t.Fatalf("status=%d want=%d body_len=%d", rec.Code, http.StatusBadRequest, rec.Body.Len())
			}
			if muse.calls != 0 || cache.refetches != 0 {
				t.Fatalf("setter calls=%d refetches=%d", muse.calls, cache.refetches)
			}
		})
	}
}

func Test_MuseCredentials_not_found_while_muse_is_disabled(t *testing.T) {
	// Given
	cache := newFakeCache(entry("Cursor", 0, 0, nil))
	handler := api.NewHandler(api.Options{Cache: cache, Muse: &fakeMuse{}, Poller: cache, ProviderNames: []string{"Cursor"}})
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPut, "/api/v1/providers/muse/credentials", strings.NewReader(`{"cookie":"a"}`))

	// When
	handler.ServeHTTP(rec, req)

	// Then
	if rec.Code != http.StatusNotFound {
		t.Fatalf("status=%d want=%d body_len=%d", rec.Code, http.StatusNotFound, rec.Body.Len())
	}
}
