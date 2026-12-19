package middleware

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestIsUpgradeRequest(t *testing.T) {
	tests := []struct {
		name    string
		headers map[string][]string
		want    bool
	}{
		{
			name:    "canonical websocket handshake",
			headers: map[string][]string{"Connection": {"Upgrade"}, "Upgrade": {"websocket"}},
			want:    true,
		},
		{
			name:    "lowercase header values",
			headers: map[string][]string{"Connection": {"upgrade"}, "Upgrade": {"websocket"}},
			want:    true,
		},
		{
			name:    "token list with keep-alive",
			headers: map[string][]string{"Connection": {"keep-alive, Upgrade"}, "Upgrade": {"websocket"}},
			want:    true,
		},
		{
			name:    "token list with padding and mixed case",
			headers: map[string][]string{"Connection": {"  KEEP-ALIVE ,  uPgRaDe  "}, "Upgrade": {"websocket"}},
			want:    true,
		},
		{
			name:    "upgrade token in a second Connection header",
			headers: map[string][]string{"Connection": {"keep-alive", "Upgrade"}, "Upgrade": {"websocket"}},
			want:    true,
		},
		{
			name:    "h2c upgrade",
			headers: map[string][]string{"Connection": {"Upgrade, HTTP2-Settings"}, "Upgrade": {"h2c"}},
			want:    true,
		},
		{
			name:    "connection upgrade without an Upgrade header",
			headers: map[string][]string{"Connection": {"Upgrade"}},
			want:    false,
		},
		{
			name:    "Upgrade header without connection upgrade",
			headers: map[string][]string{"Upgrade": {"websocket"}},
			want:    false,
		},
		{
			name:    "Upgrade header with an unrelated Connection token",
			headers: map[string][]string{"Connection": {"keep-alive"}, "Upgrade": {"websocket"}},
			want:    false,
		},
		{
			name:    "empty Upgrade header value",
			headers: map[string][]string{"Connection": {"Upgrade"}, "Upgrade": {""}},
			want:    false,
		},
		{
			name:    "token that merely contains upgrade as a substring",
			headers: map[string][]string{"Connection": {"upgrade-insecure-requests"}, "Upgrade": {"websocket"}},
			want:    false,
		},
		{
			name:    "plain request",
			headers: nil,
			want:    false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := httptest.NewRequest(http.MethodGet, "/ws", nil)
			for key, values := range tt.headers {
				for _, v := range values {
					r.Header.Add(key, v)
				}
			}

			if got := IsUpgradeRequest(r); got != tt.want {
				t.Errorf("IsUpgradeRequest() = %v, want %v (headers %v)", got, tt.want, tt.headers)
			}
		})
	}
}

// TestIsUpgradeRequest_NilRequest guards the predicate against a nil request so
// a caller in an error path cannot panic on it.
func TestIsUpgradeRequest_NilRequest(t *testing.T) {
	if IsUpgradeRequest(nil) {
		t.Error("IsUpgradeRequest(nil) = true, want false")
	}
	if IsUpgradeRequest(&http.Request{}) {
		t.Error("IsUpgradeRequest(&http.Request{}) = true, want false")
	}
}
