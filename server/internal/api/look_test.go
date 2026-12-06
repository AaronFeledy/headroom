package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/AaronFeledy/claude-usage-widget/server/internal/poller"
)

type lookPoller struct {
	limitedRefresh
	starts bool
	calls  int
}

func (p *lookPoller) RequestLook() bool {
	p.calls++
	return p.starts
}

func Test_Look_returns_reading_or_no_content(t *testing.T) {
	for _, tc := range []struct {
		name   string
		starts bool
		status int
	}{
		{"eligible", true, http.StatusAccepted},
		{"ineligible", false, http.StatusNoContent},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := &lookPoller{starts: tc.starts}
			h := NewHandler(Options{Poller: p})
			w := httptest.NewRecorder()
			h.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/api/v1/usage/look", nil))
			if w.Code != tc.status || p.calls != 1 || w.Header().Get("Retry-After") != "" {
				t.Fatalf("status = %d, calls = %d, Retry-After = %q", w.Code, p.calls, w.Header().Get("Retry-After"))
			}
			if !tc.starts {
				if w.Body.Len() != 0 {
					t.Fatal("204 contained a response body")
				}
				return
			}
			var body map[string]string
			if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil || len(body) != 1 || body["status"] != "reading" {
				t.Fatal("202 did not contain only the reading status")
			}
		})
	}
}

func Test_Look_rejects_invalid_and_unauthenticated_requests(t *testing.T) {
	for _, tc := range []struct {
		name, method, suffix, body, header, value string
		status                                    int
	}{
		{"origin", "POST", "", "", "Origin", "https://example.invalid", 403},
		{"fetch-site", "POST", "", "", "Sec-Fetch-Site", "none", 403},
		{"body", "POST", "", "{}", "", "", 400},
		{"query", "POST", "?x=1", "", "", "", 400},
		{"empty query", "POST", "?", "", "", "", 400},
		{"not a provider GET", "GET", "", "", "", "", 405},
		{"wrong bearer", "POST", "", "", "Authorization", "Bearer wrong", 401},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := &lookPoller{starts: true}
			h := NewHandler(Options{AuthToken: "synthetic-token", Poller: p, Cache: poller.New(poller.Options{})})
			r := httptest.NewRequest(tc.method, "/api/v1/usage/look"+tc.suffix, strings.NewReader(tc.body))
			r.Header.Set("Authorization", "Bearer synthetic-token")
			if tc.header != "" {
				r.Header.Set(tc.header, tc.value)
			}
			w := httptest.NewRecorder()
			h.ServeHTTP(w, r)
			if w.Code != tc.status || p.calls != 0 {
				t.Fatalf("status = %d, want %d; calls = %d", w.Code, tc.status, p.calls)
			}
			if tc.status == http.StatusMethodNotAllowed && w.Header().Get("Allow") != http.MethodPost {
				t.Fatal("missing Allow: POST")
			}
		})
	}
}
