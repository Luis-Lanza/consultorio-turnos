package main

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestHealth(t *testing.T) {
	for _, tc := range []struct {
		name, method string
		failure      error
		code         int
		body         string
		calls        int
	}{
		{"healthy", "GET", nil, 200, "{\"status\":\"ok\"}\n", 1},
		{"unavailable", "GET", errors.New("private database path"), 503, "{\"status\":\"unavailable\"}\n", 1},
		{"method", "POST", nil, 405, "{\"error\":\"method not allowed\"}\n", 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0
			handler := healthHandler(func(context.Context) error { calls++; return tc.failure })
			response := httptest.NewRecorder()
			handler.ServeHTTP(response, httptest.NewRequest(tc.method, "/api/health", nil))
			if response.Code != tc.code || response.Body.String() != tc.body || calls != tc.calls {
				t.Fatalf("got code=%d body=%q calls=%d", response.Code, response.Body.String(), calls)
			}
			if response.Header().Get("Content-Type") != "application/json" {
				t.Fatal("missing JSON content type")
			}
			if tc.code == http.StatusMethodNotAllowed && response.Header().Get("Allow") != "GET" {
				t.Fatal("missing Allow header")
			}
		})
	}
}
