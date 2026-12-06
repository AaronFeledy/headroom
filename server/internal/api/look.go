package api

import "net/http"

type usageLookReader interface {
	RequestLook() bool
}

func (h *handler) lookUsage(w http.ResponseWriter, r *http.Request) {
	if !acceptUsageSignal(w, r, "invalid look request") {
		return
	}
	reader, ok := h.poller.(usageLookReader)
	if !ok || !reader.RequestLook() {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	writeJSON(w, http.StatusAccepted, struct {
		Status string `json:"status"`
	}{Status: "reading"})
}
