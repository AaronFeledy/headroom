package api

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"strings"

	"github.com/AaronFeledy/claude-usage-widget/server/accountconfig"
	"github.com/AaronFeledy/claude-usage-widget/server/internal/providercatalog"
)

type ProviderEnablement interface {
	Enabled(string) bool
	EnabledNames() []string
}

type ProviderControl interface {
	Providers(context.Context) []Provider
	SetEnabled(context.Context, ProviderRequest) (ProviderChange, error)
}

type Provider struct {
	ID       string         `json:"id"`
	Name     string         `json:"name"`
	Enabled  bool           `json:"enabled"`
	LockedBy *string        `json:"locked_by"`
	Terms    *ProviderTerms `json:"terms"`
	CLI      *ProviderCLI   `json:"cli"`
}

// ProviderCLI reports the command-line tool a provider runs, for the server's
// own platform and environment. It is nil for a provider without one and when
// the lookup did not finish within the request's deadline.
type ProviderCLI struct {
	Command        string  `json:"command"`
	State          string  `json:"state"`
	Version        *string `json:"version"`
	Installable    bool    `json:"installable"`
	Platform       *string `json:"platform"`
	InstallDir     *string `json:"install_dir"`
	InstallCommand *string `json:"install_command"`
}

type ProviderTerms struct {
	ID    string             `json:"id"`
	Text  string             `json:"text"`
	Links []ProviderTermLink `json:"links"`
}

type ProviderTermLink struct {
	Label string `json:"label"`
	URL   string `json:"url"`
}

func ProviderNotice(terms *accountconfig.Terms) *ProviderTerms {
	if terms == nil {
		return nil
	}
	links := make([]ProviderTermLink, 0, len(terms.Links))
	for _, link := range terms.Links {
		links = append(links, ProviderTermLink{Label: link.Label, URL: link.URL})
	}
	return &ProviderTerms{ID: terms.ID, Text: terms.Text, Links: links}
}

type ProviderRequest struct {
	ID      string
	Enabled bool
	TermsID string
}

type ProviderChange struct {
	Provider    Provider `json:"provider"`
	Changed     bool     `json:"changed"`
	ConfigSaved string   `json:"config_saved"`
}

var ErrProviderUnavailable = errors.New("could not initialize the provider")

const providerDirectoryPath = "/api/v1/providers"

type trustedProviderTransportKey struct{}

// TrustedProviderTransport marks only requests received on the authenticated
// local socket used by SSH. Client headers are not involved.
func TrustedProviderTransport(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ctx := context.WithValue(r.Context(), trustedProviderTransportKey{}, true)
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

func (h *handler) providerTransportAllowed(w http.ResponseWriter, r *http.Request) bool {
	if h.authToken != "" && r.TLS == nil && r.Context().Value(trustedProviderTransportKey{}) != true {
		writeCodedError(w, http.StatusForbidden, "tls_required", "provider settings require HTTPS or SSH")
		return false
	}
	if len(r.Header.Values("Origin")) > 0 || len(r.Header.Values("Sec-Fetch-Site")) > 0 {
		writeError(w, http.StatusForbidden, "browser requests are not allowed")
		return false
	}
	return true
}

func (h *handler) providerDirectory(w http.ResponseWriter, r *http.Request) {
	if h.providerTransportAllowed(w, r) {
		writeJSON(w, http.StatusOK, struct {
			Providers []Provider `json:"providers"`
		}{Providers: h.providerControl.Providers(r.Context())})
	}
}

func (h *handler) providerEnabled(w http.ResponseWriter, r *http.Request) {
	if !h.providerTransportAllowed(w, r) {
		return
	}
	id := strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, providerDirectoryPath+"/"), "/enabled")
	if _, ok := providercatalog.Lookup(id); !ok {
		writeCodedError(w, http.StatusNotFound, "unknown_provider", accountconfig.ErrUnknownProvider.Error())
		return
	}
	mediaType, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || !strings.EqualFold(mediaType, "application/json") {
		writeError(w, http.StatusUnsupportedMediaType, "Content-Type must be application/json")
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 1024)
	defer r.Body.Close()
	request, ok := decodeProviderRequest(json.NewDecoder(r.Body), id)
	if !ok {
		writeCodedError(w, http.StatusBadRequest, "invalid_request", "invalid JSON")
		return
	}
	change, err := h.providerControl.SetEnabled(r.Context(), request)
	if err != nil {
		writeProviderError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, change)
}

func decodeProviderRequest(decoder *json.Decoder, id string) (ProviderRequest, bool) {
	request := ProviderRequest{ID: id}
	if token, err := decoder.Token(); err != nil || token != json.Delim('{') {
		return ProviderRequest{}, false
	}
	var enabled *bool
	var terms *string
	for decoder.More() {
		key, err := decoder.Token()
		if err != nil {
			return ProviderRequest{}, false
		}
		switch key {
		case "enabled":
			if enabled != nil || decoder.Decode(&enabled) != nil || enabled == nil {
				return ProviderRequest{}, false
			}
		case "terms_accepted":
			if terms != nil || decoder.Decode(&terms) != nil || terms == nil {
				return ProviderRequest{}, false
			}
		default:
			return ProviderRequest{}, false
		}
	}
	if token, err := decoder.Token(); err != nil || token != json.Delim('}') || enabled == nil {
		return ProviderRequest{}, false
	}
	if _, err := decoder.Token(); err != io.EOF {
		return ProviderRequest{}, false
	}
	request.Enabled = *enabled
	if terms != nil {
		request.TermsID = *terms
	}
	return request, true
}

func writeProviderError(w http.ResponseWriter, err error) {
	var terms *accountconfig.TermsRequiredError
	if errors.As(err, &terms) {
		writeJSON(w, http.StatusConflict, struct {
			codedErrorResponse
			Terms *ProviderTerms `json:"terms"`
		}{codedErrorResponse{Error: terms.Error(), Code: "terms_required"}, ProviderNotice(terms.Terms)})
		return
	}
	if errors.Is(err, accountconfig.ErrUnknownProvider) {
		writeCodedError(w, http.StatusNotFound, "unknown_provider", accountconfig.ErrUnknownProvider.Error())
		return
	}
	for _, refusal := range []struct {
		cause error
		code  string
	}{
		{accountconfig.ErrLockedByEnvironment, "locked_environment"},
		{accountconfig.ErrRestartRequired, "restart_required"},
		{accountconfig.ErrAutomaticResetArmed, "automatic_reset_armed"},
		{accountconfig.ErrAutomaticResetUnverified, "automatic_reset_unverified"},
		{ErrProviderUnavailable, "provider_unavailable"},
		{accountconfig.ErrConfigBusy, "config_busy"},
		{accountconfig.ErrConfigUnreadable, "config_unreadable"},
		{accountconfig.ErrConfigUnwritable, "config_unwritable"},
		{accountconfig.ErrUnsupportedProviderLayout, "config_unsupported"},
	} {
		if errors.Is(err, refusal.cause) {
			writeCodedError(w, http.StatusConflict, refusal.code, refusal.cause.Error())
			return
		}
	}
	writeCodedError(w, http.StatusConflict, "config_invalid", "invalid server configuration")
}
