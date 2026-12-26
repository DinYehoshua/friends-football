package server

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func envOf(m map[string]string) func(string) string {
	return func(k string) string { return m[k] }
}

func TestDevModeEnabledGuards(t *testing.T) {
	cases := []struct {
		name string
		env  map[string]string
		want bool
	}{
		{"off by default", map[string]string{}, false},
		{"explicit local opt-in", map[string]string{"FF_DEV_MODE": "1"}, true},
		{"other values do not enable", map[string]string{"FF_DEV_MODE": "true"}, false},
		{"postgres DATABASE_URL blocks", map[string]string{"FF_DEV_MODE": "1", "DATABASE_URL": "postgres://x"}, false},
		{"render marker blocks", map[string]string{"FF_DEV_MODE": "1", "RENDER": "true"}, false},
		{"render commit blocks", map[string]string{"FF_DEV_MODE": "1", "RENDER_GIT_COMMIT": "abc"}, false},
		{"production FF_ENV blocks", map[string]string{"FF_DEV_MODE": "1", "FF_ENV": "production"}, false},
		{"production APP_ENV blocks", map[string]string{"FF_DEV_MODE": "1", "APP_ENV": "Production"}, false},
		{"production NODE_ENV blocks", map[string]string{"FF_DEV_MODE": "1", "NODE_ENV": "production"}, false},
	}
	for _, c := range cases {
		if got := devModeEnabled(envOf(c.env)); got != c.want {
			t.Errorf("%s: devModeEnabled = %v, want %v", c.name, got, c.want)
		}
	}
}

func TestDevLoginHiddenWhenDisabled(t *testing.T) {
	t.Setenv("FF_DEV_MODE", "")
	s := &Server{}
	req := httptest.NewRequest(http.MethodPost, "/api/dev/login", strings.NewReader(`{"player_id":1}`))
	req.RemoteAddr = "127.0.0.1:1234"
	rec := httptest.NewRecorder()
	s.handleDevLogin(rec, req)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("disabled dev login: got %d, want 404", rec.Code)
	}
	if rec.Header().Get("Set-Cookie") != "" {
		t.Fatal("disabled dev login must not set a session cookie")
	}
}

func TestDevLoginRejectsNonLoopback(t *testing.T) {
	t.Setenv("FF_DEV_MODE", "1")
	t.Setenv("DATABASE_URL", "")
	s := &Server{}
	req := httptest.NewRequest(http.MethodPost, "/api/dev/login", strings.NewReader(`{"player_id":1}`))
	req.RemoteAddr = "203.0.113.7:1234"
	rec := httptest.NewRecorder()
	s.handleDevLogin(rec, req)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("non-loopback dev login: got %d, want 404", rec.Code)
	}
}
