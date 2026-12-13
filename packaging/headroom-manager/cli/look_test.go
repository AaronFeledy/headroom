package cli

import (
	"bufio"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"
)

const museLookUsage = `[{"provider_name":"Muse","error":null,"is_success":true,"needs_reauth":false,"buckets":[]}]`

type lookMode struct {
	name, first string
	args, env   []string
	terminal    bool
	want        int32
}

func TestDashboardSendsLookOnlyOnStartupWithMuse(t *testing.T) {
	for _, test := range []lookMode{
		{name: "live", first: museLookUsage, terminal: true, want: 1},
		{name: "no Muse initially", first: `[]`, terminal: true},
		{name: "first read failed", terminal: true},
		{name: "piped", first: museLookUsage},
		{name: "piped watch", first: museLookUsage, args: []string{"--watch"}},
		{name: "TERM=dumb", first: museLookUsage, args: []string{"--watch"}, env: []string{"TERM=dumb"}, terminal: true},
		{name: "once", first: museLookUsage, args: []string{"--once"}, terminal: true},
		{name: "plain", first: museLookUsage, args: []string{"--plain"}, terminal: true},
		{name: "watch plain", first: museLookUsage, args: []string{"--watch", "--plain"}, terminal: true},
		{name: "json", first: museLookUsage, args: []string{"--json"}, terminal: true},
		{name: "watch JSON", first: museLookUsage, args: []string{"--watch", "--json"}, terminal: true},
	} {
		for _, transport := range []string{"url", "localhost", "ssh", "desktop"} {
			t.Run(test.name+"/"+transport, func(t *testing.T) {
				want := test.want
				if transport == "desktop" && (test.name == "no Muse initially" || test.name == "first read failed") {
					want = 1 // The request arrives before the CLI knows what the desktop has.
				}
				_, _ = runLookDashboard(t, lookFixture{mode: test, transport: transport, want: want, status: http.StatusNoContent})
			})
		}
	}
}

type lookFixture struct {
	mode      lookMode
	transport string
	want      int32
	status    int
}

func runLookDashboard(t *testing.T, fixture lookFixture) (string, string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	options, stdout, stderr := baseOptions(nil)
	options.Env = append([]string{}, fixture.mode.env...)
	options.IsTerminal = func(io.Writer) bool { return fixture.mode.terminal }
	options.WatchInterval = time.Millisecond
	var looks atomic.Int32
	reads := 0
	read := func() ([]byte, error) {
		reads++
		switch reads {
		case 1:
			if fixture.mode.first == "" {
				return nil, errors.New("usage is offline")
			}
			return []byte(fixture.mode.first), nil
		case 4:
			cancel()
			return nil, context.Canceled
		default:
			return []byte(museLookUsage), nil
		}
	}
	look := func() error {
		looks.Add(1)
		if fixture.status == 0 {
			return errors.New("look transport failed")
		}
		return nil
	}
	host, prefix := "127.0.0.1:7823", ""
	if fixture.transport == "url" {
		host, prefix = "usage.example", "/prefix"
		options.Args = []string{"--url", "http://" + host + prefix}
	}
	options.HTTPClient.Transport = roundTripFunc(func(req *http.Request) (*http.Response, error) {
		if fixture.transport == "desktop" || fixture.transport == "ssh" {
			t.Error("usage unexpectedly crossed to HTTP")
			return nil, errors.New("unexpected HTTP request")
		}
		if req.URL.Host != host || req.URL.RawQuery != "" || req.Body != nil || req.Header.Get("Authorization") != "" {
			t.Error("request did not preserve the unauthenticated usage base and empty body")
		}
		switch {
		case req.URL.Path == prefix+"/api/v1/usage/look" && req.Method == http.MethodPost:
			if err := look(); err != nil {
				return nil, err
			}
			return &http.Response{StatusCode: fixture.status, Body: http.NoBody}, nil
		case req.URL.Path == prefix+"/api/v1/usage" && req.Method == http.MethodGet:
			body, err := read()
			if err != nil {
				return nil, err
			}
			return response(body), nil
		default:
			t.Error("unexpected HTTP method/path")
			return nil, errors.New("unexpected HTTP request")
		}
	})
	switch fixture.transport {
	case "localhost":
		options.Env = append(options.Env, "HEADROOM_AUTH_TOKEN=ignore-for-discovery")
		options.FetchLocal = func(context.Context) (LocalSnapshot, error) { return LocalSnapshot{}, ErrLocalUnavailable }
	case "ssh":
		options.Args = []string{"--ssh", "user@usage.example"}
		options.RunSSH = func(_ context.Context, _ string, _ []string, frame []byte) ([]byte, []byte, error) {
			var request struct {
				Schema int
				Method string
				Path   string
				Body   *string
			}
			if json.Unmarshal(frame, &request) != nil || request.Schema != 1 || request.Body == nil || *request.Body != "" {
				t.Error("invalid body or schema in SSH frame")
				return nil, nil, errors.New("invalid SSH frame")
			}
			status := http.StatusOK
			var body []byte
			var err error
			switch {
			case request.Method == http.MethodGet && request.Path == "/api/v1/usage":
				body, err = read()
			case request.Method == http.MethodPost && request.Path == "/api/v1/usage/look":
				status, err = fixture.status, look()
			default:
				t.Error("unexpected SSH method/path")
				err = errors.New("invalid SSH request")
			}
			return fmt.Appendf(nil, "{\"schema\":1,\"status\":%d,\"body\":%q}\n", status, base64.StdEncoding.EncodeToString(body)), nil, err
		}
	case "desktop":
		options.FetchLocal = func(ctx context.Context) (LocalSnapshot, error) {
			var request struct {
				Schema  int
				Product string
				Command string
				Look    *bool
			}
			if json.Unmarshal(DesktopUsageRequest(ctx), &request) != nil ||
				request.Schema != 1 || request.Product != "Headroom" || request.Command != "usage" {
				t.Error("invalid desktop snapshot request")
			}
			if request.Look != nil {
				if !*request.Look || reads != 0 {
					t.Error("unexpected look member in desktop snapshot request")
				}
				looks.Add(1)
			}
			body, err := read() // A legacy desktop ignores the member completely.
			return LocalSnapshot{Body: body, Status: "ready"}, err
		}
	}
	options.Args = append(options.Args, fixture.mode.args...)
	if err := Run(ctx, options); err != nil {
		t.Fatal(err)
	}
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		t.Fatal("dashboard did not finish")
	}
	if got := looks.Load(); got != fixture.want {
		t.Fatalf("look requests: got %d, want %d", got, fixture.want)
	}
	return stdout.String(), stderr.String()
}

func TestDashboardLookRepliesDoNotChangeOutput(t *testing.T) {
	mode := lookMode{terminal: true, first: museLookUsage}
	wantOut, wantErr := runLookDashboard(t, lookFixture{mode, "desktop", 1, 0})
	for _, fixture := range []lookFixture{
		{mode, "url", 1, http.StatusAccepted},
		{mode, "url", 1, http.StatusNoContent},
		{mode, "url", 1, http.StatusMethodNotAllowed},
		{mode, "ssh", 1, http.StatusBadRequest},
		{mode, "url", 1, 0},
	} {
		t.Run(fmt.Sprintf("%s/%d", fixture.transport, fixture.status), func(t *testing.T) {
			gotOut, gotErr := runLookDashboard(t, fixture)
			if gotOut != wantOut || gotErr != wantErr || gotErr != "" {
				t.Fatal("look changed dashboard output")
			}
		})
	}
}

type lookWriterFunc func([]byte) (int, error)

func (write lookWriterFunc) Write(body []byte) (int, error) { return write(body) }

func TestDashboardRendersBeforeStartingLook(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		options, stdout, _ := baseOptions(nil)
		options.IsTerminal = func(io.Writer) bool { return true }
		rendered := make(chan struct{})
		options.Stdout = lookWriterFunc(func(body []byte) (int, error) {
			n, err := stdout.Write(body)
			if strings.Contains(string(body), "Muse") {
				close(rendered)
			}
			return n, err
		})
		var gets, posts atomic.Int32
		options.HTTPClient.Transport = roundTripFunc(func(req *http.Request) (*http.Response, error) {
			if req.Method == http.MethodGet {
				gets.Add(1)
				return response([]byte(museLookUsage)), nil
			}
			select {
			case <-rendered:
			default:
				t.Error("look started before the first snapshot was rendered")
			}
			posts.Add(1)
			reply := response([]byte(`{"status":"reading"}`))
			reply.StatusCode = http.StatusAccepted
			return reply, nil
		})
		done := make(chan error, 1)
		go func() { done <- Run(ctx, options) }()
		synctest.Wait()
		if gets.Load() != 1 || posts.Load() != 1 {
			t.Errorf("before the next tick: got %d reads and %d looks, want one each", gets.Load(), posts.Load())
		}
		cancel()
		if err := <-done; err != nil {
			t.Fatal(err)
		}
	})
}

func TestDashboardExitWithBlockedLook(t *testing.T) {
	control, wantOut, wantErr := baseOptions(nil)
	control.IsTerminal = func(io.Writer) bool { return true }
	control.FetchLocal = func(context.Context) (LocalSnapshot, error) {
		return LocalSnapshot{Body: []byte(museLookUsage), Status: "ready"}, nil
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	control.Stdout = lookWriterFunc(func(body []byte) (int, error) {
		n, err := wantOut.Write(body)
		if strings.Contains(string(body), "Muse") {
			cancel()
		}
		return n, err
	})
	if err := Run(ctx, control); err != nil {
		t.Fatal(err)
	}
	for _, transport := range []string{"ssh", "http"} {
		t.Run(transport, func(t *testing.T) {
			options, stdout, stderr := baseOptions(nil)
			options.IsTerminal = control.IsTerminal
			started, release := make(chan struct{}), make(chan struct{})
			switch transport {
			case "ssh":
				options.Args = []string{"--ssh", "user@usage.example"}
				options.RunSSH = func(_ context.Context, _ string, _ []string, frame []byte) ([]byte, []byte, error) {
					var request struct{ Method string }
					if err := json.Unmarshal(frame, &request); err != nil {
						return nil, nil, err
					}
					if request.Method == http.MethodGet {
						return fmt.Appendf(nil, "{\"schema\":1,\"status\":200,\"body\":%q}\n",
							base64.StdEncoding.EncodeToString([]byte(museLookUsage))), nil, nil
					}
					close(started)
					<-release // Simulate inherited pipes holding Wait open after cancellation.
					return nil, nil, errors.New("released blocked look")
				}
			case "http":
				server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					if r.Method == http.MethodGet {
						fmt.Fprint(w, museLookUsage)
						return
					}
					close(started)
					<-release // No headers or body while the dashboard is shutting down.
				}))
				defer server.Close()
				options.Args = []string{"--url", server.URL}
				options.HTTPClient = server.Client()
			}
			ctx, cancel := context.WithCancel(t.Context())
			finished := make(chan struct{})
			var runErr error
			go func() {
				defer close(finished)
				runErr = Run(ctx, options)
			}()
			defer func() {
				close(release)
				cancel()
				<-finished
			}()
			select {
			case <-started:
			case <-time.After(3 * time.Second):
				t.Fatal("look did not start")
			}
			cancel()
			select {
			case <-finished:
			case <-time.After(2 * time.Second):
				t.Fatal("blocked look prevented dashboard exit")
			}
			if runErr != nil || stdout.String() != wantOut.String() || stderr.String() != wantErr.String() {
				t.Fatal("blocked look changed the output or exit status")
			}
		})
	}
}

type lookTLSListener struct {
	net.Listener
	config *tls.Config
}

func (listener lookTLSListener) Accept() (net.Conn, error) {
	conn, err := listener.Listener.Accept()
	if err != nil {
		return nil, err
	}
	reader := bufio.NewReader(conn)
	conn.SetReadDeadline(time.Now().Add(time.Second))
	first, err := reader.Peek(1)
	conn.SetReadDeadline(time.Time{})
	if err != nil {
		conn.Close()
		return nil, err
	}
	buffered := lookBufferedConn{conn, reader}
	if first[0] == 22 { // TLS handshake record
		return tls.Server(buffered, listener.config), nil
	}
	return buffered, nil
}

type lookBufferedConn struct {
	net.Conn
	reader *bufio.Reader
}

func (conn lookBufferedConn) Read(body []byte) (int, error) { return conn.reader.Read(body) }

func lookCertificate(t *testing.T) *tls.Certificate {
	t.Helper()
	public, private, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	template := &x509.Certificate{
		SerialNumber: big.NewInt(1), DNSNames: []string{"localhost"}, IPAddresses: []net.IP{net.IPv4(127, 0, 0, 1)},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour),
	}
	der, err := x509.CreateCertificate(rand.Reader, template, template, public, private)
	if err != nil {
		t.Fatal(err)
	}
	leaf, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatal(err)
	}
	return &tls.Certificate{Certificate: [][]byte{der}, PrivateKey: private, Leaf: leaf}
}

func TestUsageLookReusesVerifiedHTTPConnection(t *testing.T) {
	type requests struct{ proof, plainRead, plainLook, secureRead, secureLook int32 }
	for _, test := range []struct {
		name                              string
		trusted, noProof, swap, emptyPort bool
		want                              requests
	}{
		{name: "upgraded", want: requests{proof: 1, secureRead: 1, secureLook: 1}},
		{name: "failed upgrade", noProof: true, want: requests{proof: 1}},
		{name: "trusted HTTPS", trusted: true, want: requests{secureRead: 1, secureLook: 1}},
		{name: "normalized HTTPS", trusted: true, emptyPort: true, want: requests{secureRead: 1, secureLook: 1}},
		{name: "changed certificate", swap: true, want: requests{proof: 1, secureRead: 1}},
	} {
		t.Run(test.name, func(t *testing.T) {
			cert := lookCertificate(t)
			var current atomic.Pointer[tls.Certificate]
			current.Store(cert)
			var proof, plainRead, plainLook, secureRead, secureLook atomic.Int32
			const token = "fixture-token"
			server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Connection", "close") // Force a new handshake for the look.
				if r.URL.Path == "/prefix/api/v1/tls/proof" {
					proof.Add(1)
					if r.TLS == nil || r.Method != http.MethodGet || r.Header.Get("Authorization") != "" {
						t.Error("invalid TLS proof request")
					}
					if test.noProof {
						w.WriteHeader(http.StatusNotFound)
						return
					}
					hash := sha256.Sum256(current.Load().Certificate[0])
					fingerprint := hex.EncodeToString(hash[:])
					fmt.Fprintf(w, `{"certificate_sha256":%q,"proof":%q}`, fingerprint,
						hex.EncodeToString(proofMessage(token, r.URL.Query().Get("nonce"), fingerprint)))
					return
				}
				if r.Header.Get("Authorization") != "Bearer "+token || r.ContentLength != 0 || r.URL.RawQuery != "" {
					t.Error("invalid authenticated usage or look request")
				}
				switch {
				case r.URL.Path == "/prefix/api/v1/usage" && r.Method == http.MethodGet:
					if r.TLS == nil {
						plainRead.Add(1)
					} else {
						secureRead.Add(1)
					}
					fmt.Fprint(w, museLookUsage)
				case r.URL.Path == "/prefix/api/v1/usage/look" && r.Method == http.MethodPost:
					if r.TLS == nil {
						plainLook.Add(1)
					} else {
						secureLook.Add(1)
					}
					w.WriteHeader(http.StatusNoContent)
				default:
					t.Error("unexpected HTTP method/path")
					w.WriteHeader(http.StatusNotFound)
				}
			}))
			server.Config.ErrorLog = log.New(io.Discard, "", 0)
			server.Listener = lookTLSListener{server.Listener, &tls.Config{
				GetCertificate: func(*tls.ClientHelloInfo) (*tls.Certificate, error) { return current.Load(), nil },
			}}
			server.Start()
			defer server.Close()
			client := &http.Client{Timeout: 3 * time.Second}
			base := server.URL + "/prefix"
			if test.trusted {
				roots := x509.NewCertPool()
				roots.AddCert(cert.Leaf)
				transport := &http.Transport{TLSClientConfig: &tls.Config{RootCAs: roots}}
				base = "https" + strings.TrimPrefix(base, "http")
				if test.emptyPort {
					base = "https://localhost:/prefix"
					transport.DialContext = func(ctx context.Context, network, address string) (net.Conn, error) {
						if address != "localhost:443" {
							return nil, errors.New("unexpected normalized address")
						}
						return (&net.Dialer{}).DialContext(ctx, network, server.Listener.Addr().String())
					}
				}
				client.Transport = transport
			}
			var look lookAction
			options := Options{Env: []string{"HEADROOM_AUTH_TOKEN=" + token}, HTTPClient: client, startupLook: &look}.defaults()
			defer options.HTTPClient.CloseIdleConnections()
			if _, _, err := fetchUsage(t.Context(), options, dashboardFlags{url: base}); (err != nil) != test.noProof {
				t.Fatalf("unexpected usage result: %v", err)
			}
			if test.swap {
				current.Store(lookCertificate(t))
			}
			var lookErr error
			if look != nil {
				lookErr = look(t.Context())
			}
			if (lookErr != nil) != test.swap {
				t.Fatal("look did not honor the certificate from the usage read")
			}
			got := requests{proof.Load(), plainRead.Load(), plainLook.Load(), secureRead.Load(), secureLook.Load()}
			if got != test.want {
				t.Fatalf("requests: got %+v, want %+v", got, test.want)
			}
			if len(options.tlsSession.entries) != 1 {
				t.Fatal("look changed the usage read's TLS session")
			}
		})
	}
}
