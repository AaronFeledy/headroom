package muse_test

import (
	"database/sql"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	_ "modernc.org/sqlite"

	"github.com/AaronFeledy/claude-usage-widget/server/internal/providers/muse"
	"github.com/AaronFeledy/claude-usage-widget/server/internal/winprofile"
)

const (
	firstActionID  = "40" + "0123456789abcdef0123456789abcdef01234567"
	secondActionID = "40" + "fedcba9876543210fedcba9876543210fedcba98"
	plansActionID  = "40" + "1111111111111111111111111111111111111111"
	browserValue   = "browser-session-value"
	pushedValue    = "pushed-session-value"
)

// recorded is one request the fake site saw. Cookie values are compared,
// never printed.
type recorded struct {
	method, path, cookie, body string
	header                     http.Header
}

// fakeSite serves muse.ai's page, script chunks, and usage action. The
// settings chunk advertises chunkID; the action answers only acceptedID and
// treats any other ID as unknown with staleStatus.
type fakeSite struct {
	server      *httptest.Server
	mu          sync.Mutex
	chunkID     string
	acceptedID  string
	staleStatus int
	signedIn    map[string]bool
	reply       string
	page        func(w http.ResponseWriter, value string) bool
	action      func(w http.ResponseWriter, value string) bool
	requests    []recorded
}

func newSite(t *testing.T) *fakeSite {
	t.Helper()
	site := &fakeSite{chunkID: firstActionID, acceptedID: firstActionID, staleStatus: http.StatusConflict, reply: usageReply(28, "0", "null")}
	site.server = httptest.NewServer(http.HandlerFunc(site.serve))
	t.Cleanup(site.server.Close)
	return site
}

func (s *fakeSite) serve(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	s.mu.Lock()
	defer s.mu.Unlock()
	s.requests = append(s.requests, recorded{method: r.Method, path: r.URL.Path, cookie: r.Header.Get("Cookie"), body: string(body), header: r.Header.Clone()})
	value, _ := strings.CutPrefix(r.Header.Get("Cookie"), "hatch_sess=")
	switch {
	case r.Method == http.MethodGet && r.URL.Path == "/":
		if s.page != nil && s.page(w, value) {
			return
		}
		if !s.signedIn[value] {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		fmt.Fprint(w, `<html><script src="/_next/static/chunks/loader-1.js"></script><script src="/_next/static/immutable/chunks/app~2.js"></script><link href="/_next/static/chunks/loader-1.js"></html>`)
	case r.Method == http.MethodGet && r.URL.Path == "/_next/static/chunks/loader-1.js":
		fmt.Fprint(w, `(self.TURBOPACK||[]).push([{434304,e=>{e.v(t=>Promise.all(["static/chunks/settings-9.js"].map(t=>e.l(t))).then(()=>t(77)))}}])`)
	case r.Method == http.MethodGet && r.URL.Path == "/_next/static/immutable/chunks/app~2.js":
		fmt.Fprint(w, `n.A(434304).then(({preloadHatchSettingsData:e})=>e())`)
	case r.Method == http.MethodGet && r.URL.Path == "/_next/static/chunks/settings-9.js":
		fmt.Fprintf(w, `let a=(0,r.createServerReference)(%q,r.callServer,void 0,r.findSourceMapURL,"fetchSubscriptionPlansAction"),b=(0,r.createServerReference)(%q,r.callServer,void 0,r.findSourceMapURL,"fetchSubscriptionAction");`, plansActionID, s.chunkID)
	case r.Method == http.MethodPost && r.URL.Path == "/":
		if s.action != nil && s.action(w, value) {
			return
		}
		if !s.signedIn[value] {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusUnauthorized)
			fmt.Fprint(w, `{"error":"Authentication required"}`)
			return
		}
		if r.Header.Get("Next-Action") != s.acceptedID {
			w.WriteHeader(s.staleStatus)
			fmt.Fprint(w, "Server Action unavailable.")
			return
		}
		w.Header().Set("Content-Type", "text/x-component")
		fmt.Fprint(w, s.reply)
	default:
		w.WriteHeader(http.StatusNotFound)
	}
}

func (s *fakeSite) seen() []recorded {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]recorded(nil), s.requests...)
}

func (s *fakeSite) reset() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.requests = nil
}

func count(requests []recorded, method, path string) int {
	total := 0
	for _, request := range requests {
		if request.method == method && request.path == path {
			total++
		}
	}
	return total
}

func usageReply(percent float64, topupBalance, topupLabel string) string {
	return "0:{\"a\":\"$@1\",\"q\":\"\",\"i\":false}\n" +
		`1:{"success":true,"subscription":{"subscriptionType":"FREE","tier":{"tierId":"hatch_free","name":"Muse Free","tierCode":"HATCH_FREE","isPaid":false,"rank":0},"usage":{"state":"METERED","percentUsed":` + fmt.Sprint(percent) + `,"resetsAt":1790634838,"quotaStatus":"SUFFICIENT"},"statusSubtitle":"Weekly limit resets on Sep 28","usageRowLabel":"Muse Free","usageRowValueLabel":"28% used (2.8B tokens left)","topupBalance":` + topupBalance + `,"topupTotal":0,"topupRowLabel":"Additional tokens","topupRowValueLabel":` + topupLabel + `,"agreement":null}}` + "\n"
}

// loopbackOnly fails any request that would leave this machine.
type loopbackOnly struct{ base http.RoundTripper }

func (l loopbackOnly) RoundTrip(r *http.Request) (*http.Response, error) {
	if ip := net.ParseIP(r.URL.Hostname()); ip == nil || !ip.IsLoopback() {
		return nil, errors.New("test request left loopback")
	}
	return l.base.RoundTrip(r)
}

type providerSetup struct {
	home     string
	browsers bool
}

func newProvider(t *testing.T, site *fakeSite, setup providerSetup) *muse.Provider {
	t.Helper()
	if setup.home == "" {
		setup.home = t.TempDir()
	}
	return muse.NewProvider(muse.Options{
		BaseURL:            site.server.URL,
		Transport:          loopbackOnly{http.DefaultTransport},
		Environment:        winprofile.Environment{GOOS: "linux", Home: setup.home, Root: t.TempDir(), Env: func(string) string { return "" }},
		BrowserCredentials: setup.browsers,
	})
}

type cookieRow struct {
	host, name, value, path, originAttributes string
	expired, partitioned                      bool
}

// firefoxHome writes a synthetic Firefox profile holding rows and returns the
// home directory that contains it.
func firefoxHome(t *testing.T, rows ...cookieRow) string {
	t.Helper()
	home := t.TempDir()
	path := filepath.Join(home, ".mozilla", "firefox", "default", "cookies.sqlite")
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := db.Close(); err != nil {
			t.Error(err)
		}
	}()
	if _, err := db.Exec(`PRAGMA user_version=17; CREATE TABLE moz_cookies(
		host TEXT, name TEXT, value TEXT, expiry INTEGER, lastAccessed INTEGER, path TEXT,
		originAttributes TEXT NOT NULL, isPartitionedAttributeSet INTEGER NOT NULL,
		UNIQUE(name, host, path, originAttributes)
	)`); err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	for _, row := range rows {
		expiry := now.Add(24 * time.Hour).UnixMilli()
		if row.expired {
			expiry = now.Add(-24 * time.Hour).UnixMilli()
		}
		if row.path == "" {
			row.path = "/"
		}
		if _, err := db.Exec(`INSERT INTO moz_cookies VALUES(?,?,?,?,1,?,?,?)`, row.host, row.name, row.value, expiry, row.path, row.originAttributes, row.partitioned); err != nil {
			t.Fatalf("insert cookie fixture failed: %T", err)
		}
	}
	return home
}
