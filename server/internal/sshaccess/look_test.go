package sshaccess

import "testing"

func Test_Look_allowlist_accepts_only_exact_empty_POST(t *testing.T) {
	for _, tc := range []struct {
		name, method, path string
		body               []byte
		allowed            bool
	}{
		{"empty POST", "POST", "/api/v1/usage/look", nil, true},
		{"with body", "POST", "/api/v1/usage/look", []byte("{}"), false},
		{"GET", "GET", "/api/v1/usage/look", nil, false},
		{"with query", "POST", "/api/v1/usage/look?x=1", nil, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := allowedRequest(requestFrame{Method: tc.method, Path: tc.path, Body: tc.body}); got != tc.allowed {
				t.Errorf("%s %s allowed = %v", tc.method, tc.path, got)
			}
		})
	}
}
