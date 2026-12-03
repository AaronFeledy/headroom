package api

import (
	"encoding/json"
	"log/slog"
	"net/http"
)

func writeJSON(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	if err := json.NewEncoder(w).Encode(value); err != nil {
		slog.Default().Error("write JSON response", slog.Any("err", err))
	}
}

func writeError(w http.ResponseWriter, status int, message string) {
	writeJSON(w, status, errorResponse{Error: message})
}

type codedErrorResponse struct {
	Error string `json:"error"`
	Code  string `json:"code"`
}

func writeCodedError(w http.ResponseWriter, status int, code, message string) {
	writeJSON(w, status, codedErrorResponse{Error: message, Code: code})
}
