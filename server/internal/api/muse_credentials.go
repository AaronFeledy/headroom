package api

import (
	"net/http"
	"strings"
)

const (
	museCookiePrefix   = "hatch_sess="
	maxMuseCookieBytes = 4096
)

// museCredentials accepts a muse.ai hatch_sess value, bare or as a
// hatch_sess=<value> pair, and keeps it in the provider's memory.
func (h *handler) museCredentials(w http.ResponseWriter, r *http.Request) {
	if h.muse == nil || h.poller == nil || !h.hasProvider("muse") {
		writeError(w, http.StatusNotFound, "provider not found")
		return
	}
	request, err := decodeCredentialRequest(w, r)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if request.cookie == "" {
		writeError(w, http.StatusBadRequest, "provide exactly one cookie credential")
		return
	}
	value, ok := museCookieValue(request.cookie)
	if !ok {
		writeError(w, http.StatusBadRequest, "invalid cookie")
		return
	}
	extendCredentialWriteDeadline(w)
	h.museCredentialMu.Lock()
	defer h.museCredentialMu.Unlock()
	h.writeRefetchedProvider(w, r, "muse", func() error {
		h.muse.SetDesktopCookie(value, request.sourceName)
		return nil
	})
}

// museCookieValue accepts only RFC 6265 cookie-octets, so a value can never
// add another cookie or header to the request sent to muse.ai.
func museCookieValue(cookie string) (string, bool) {
	value := strings.TrimPrefix(cookie, museCookiePrefix)
	if value == "" || len(value) > maxMuseCookieBytes {
		return "", false
	}
	for index := range len(value) {
		switch c := value[index]; {
		case c < 0x21, c > 0x7e, c == '"', c == ',', c == ';', c == '\\':
			return "", false
		}
	}
	return value, true
}
