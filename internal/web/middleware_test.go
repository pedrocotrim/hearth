package web

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestCSRFRejectsMissingAndInvalidToken(t *testing.T) {
	s := &Server{}
	h := s.csrf(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	req := httptest.NewRequest(http.MethodPost, "/bills", nil)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("missing csrf: got %d, want 403", rec.Code)
	}
	cookie := rec.Result().Cookies()[0]
	req2 := httptest.NewRequest(http.MethodPost, "/bills", nil)
	req2.AddCookie(cookie)
	req2.Header.Set("X-CSRF-Token", "wrong")
	rec2 := httptest.NewRecorder()
	h.ServeHTTP(rec2, req2)
	if rec2.Code != http.StatusForbidden {
		t.Fatalf("wrong csrf: got %d, want 403", rec2.Code)
	}
	req3 := httptest.NewRequest(http.MethodPost, "/bills", nil)
	req3.AddCookie(cookie)
	req3.Header.Set("X-CSRF-Token", cookie.Value)
	rec3 := httptest.NewRecorder()
	h.ServeHTTP(rec3, req3)
	if rec3.Code != http.StatusOK {
		t.Fatalf("valid csrf: got %d, want 200", rec3.Code)
	}
}

func TestSecureHeaders(t *testing.T) {
	s := &Server{}
	h := s.secure(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if csp := rec.Header().Get("Content-Security-Policy"); !strings.Contains(csp, "default-src 'self'") {
		t.Fatalf("missing CSP: %q", csp)
	}
	if rec.Header().Get("X-Frame-Options") != "DENY" {
		t.Fatalf("missing X-Frame-Options")
	}
}

func TestRateLimiterPreservesActiveKeysOnOverflow(t *testing.T) {
	l := newLimiter(2, time.Minute)
	if !l.allow("hot") || !l.allow("hot") || l.allow("hot") {
		t.Fatal("hot key should be limited after 2 hits")
	}
	for i := 0; i < 10005; i++ {
		l.allow(fmt.Sprintf("k-%d", i))
	}
	if l.allow("hot") {
		t.Fatal("overflow should not wipe active hot key limit")
	}
}
