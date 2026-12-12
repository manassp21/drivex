package middleware

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"golang.org/x/time/rate"
)

func TestIPLimiterBlocksAfterBurstPerIP(t *testing.T) {
	l := NewIPLimiter(rate.Every(time.Hour), 3)
	h := l.Middleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(200)
	}))
	call := func(ip string) *httptest.ResponseRecorder {
		req := httptest.NewRequest("GET", "/", nil)
		req.RemoteAddr = ip + ":1234"
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec
	}

	for i := 0; i < 3; i++ {
		if rec := call("1.1.1.1"); rec.Code != 200 {
			t.Fatalf("request %d inside burst: got %d, want 200", i+1, rec.Code)
		}
	}
	rec := call("1.1.1.1")
	if rec.Code != 429 {
		t.Fatalf("request past burst: got %d, want 429", rec.Code)
	}
	if rec.Header().Get("Retry-After") == "" {
		t.Error("429 must carry a Retry-After header")
	}
	if rec := call("2.2.2.2"); rec.Code != 200 {
		t.Errorf("a different IP must have its own bucket: got %d", rec.Code)
	}
}

func TestForwardedHeaderIgnoredUnlessTrusted(t *testing.T) {
	l := NewIPLimiter(rate.Every(time.Hour), 1)
	h := l.Middleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(200)
	}))
	call := func(xff string) int {
		req := httptest.NewRequest("GET", "/", nil)
		req.RemoteAddr = "9.9.9.9:1"
		req.Header.Set("X-Forwarded-For", xff)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec.Code
	}
	if call("5.5.5.5") != 200 {
		t.Fatal("first request should pass")
	}
	if call("6.6.6.6") != 429 {
		t.Fatal("spoofed X-Forwarded-For must not give a fresh bucket")
	}
}