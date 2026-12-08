package routes

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func (c client) withCookie(method, path string, ck *http.Cookie) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, nil)
	if ck != nil {
		req.AddCookie(ck)
	}
	rec := httptest.NewRecorder()
	c.h.ServeHTTP(rec, req)
	return rec
}

func findCookie(rec *httptest.ResponseRecorder, name string) *http.Cookie {
	for _, ck := range rec.Result().Cookies() {
		if ck.Name == name {
			return ck
		}
	}
	return nil
}

func (c client) session() (access string, refresh *http.Cookie, loginRec *httptest.ResponseRecorder) {
	c.t.Helper()
	email := fmt.Sprintf("s%d_%d@test.com", time.Now().UnixNano(), atomic.AddInt64(&userCounter, 1))
	creds := map[string]string{"email": email, "password": "Passw0rd!x"}
	if rec := c.do("POST", "/api/users/register", "", creds); rec.Code != 201 {
		c.t.Fatalf("register: %d %s", rec.Code, rec.Body.String())
	}
	rec := c.do("POST", "/api/users/login", "", creds)
	if rec.Code != 200 {
		c.t.Fatalf("login: %d %s", rec.Code, rec.Body.String())
	}
	var out struct {
		Token string `json:"token"`
	}
	json.Unmarshal(rec.Body.Bytes(), &out)
	ck := findCookie(rec, refreshCookie)
	if out.Token == "" || ck == nil {
		c.t.Fatalf("login must return an access token and a refresh cookie: %s", rec.Body.String())
	}
	return out.Token, ck, rec
}

func TestLoginCookieIsLockedDown(t *testing.T) {
	c := setup(t)
	access, ck, _ := c.session()
	if !ck.HttpOnly {
		t.Error("refresh cookie must be HttpOnly")
	}
	if ck.Path != "/api/auth" {
		t.Errorf("cookie path = %q, want /api/auth", ck.Path)
	}
	if ck.SameSite != http.SameSiteStrictMode {
		t.Error("cookie must be SameSite=Strict")
	}
	if rec := c.do("GET", "/api/users/me", access, nil); rec.Code != 200 {
		t.Errorf("access token rejected: %d", rec.Code)
	}
}

func TestRefreshRotates(t *testing.T) {
	c := setup(t)
	_, ck1, _ := c.session()
	rec := c.withCookie("POST", "/api/auth/refresh", ck1)
	if rec.Code != 200 {
		t.Fatalf("refresh: %d %s", rec.Code, rec.Body.String())
	}
	ck2 := findCookie(rec, refreshCookie)
	if ck2 == nil || ck2.Value == ck1.Value {
		t.Fatal("refresh must issue a different refresh token")
	}
	var out struct {
		Token string `json:"token"`
	}
	json.Unmarshal(rec.Body.Bytes(), &out)
	if rec := c.do("GET", "/api/users/me", out.Token, nil); rec.Code != 200 {
		t.Errorf("new access token rejected: %d", rec.Code)
	}
}

func TestRefreshReuseRevokesWholeSession(t *testing.T) {
	c := setup(t)
	_, ck1, _ := c.session()
	rec := c.withCookie("POST", "/api/auth/refresh", ck1)
	if rec.Code != 200 {
		t.Fatalf("first refresh: %d", rec.Code)
	}
	ck2 := findCookie(rec, refreshCookie)

	if rec := c.withCookie("POST", "/api/auth/refresh", ck1); rec.Code != 401 {
		t.Fatalf("replayed old token: got %d, want 401", rec.Code)
	}
	if rec := c.withCookie("POST", "/api/auth/refresh", ck2); rec.Code != 401 {
		t.Fatalf("legit newer token after theft signal: got %d, want 401 (family revoked)", rec.Code)
	}
}

func TestRefreshRejectsMissingAndGarbage(t *testing.T) {
	c := setup(t)
	if rec := c.withCookie("POST", "/api/auth/refresh", nil); rec.Code != 401 {
		t.Errorf("no cookie: got %d", rec.Code)
	}
	bad := &http.Cookie{Name: refreshCookie, Value: "not-a-real-token"}
	if rec := c.withCookie("POST", "/api/auth/refresh", bad); rec.Code != 401 {
		t.Errorf("garbage cookie: got %d", rec.Code)
	}
}

func TestLogoutRevokes(t *testing.T) {
	c := setup(t)
	_, ck, _ := c.session()
	if rec := c.withCookie("POST", "/api/auth/logout", ck); rec.Code != 204 {
		t.Fatalf("logout: %d", rec.Code)
	}
	if rec := c.withCookie("POST", "/api/auth/refresh", ck); rec.Code != 401 {
		t.Fatalf("refresh after logout: got %d, want 401", rec.Code)
	}
}

func TestConcurrentRefreshOnlyOneWins(t *testing.T) {
	c := setup(t)
	_, ck, _ := c.session()
	var wg sync.WaitGroup
	var ok int32
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if c.withCookie("POST", "/api/auth/refresh", ck).Code == 200 {
				atomic.AddInt32(&ok, 1)
			}
		}()
	}
	wg.Wait()
	if ok != 1 {
		t.Fatalf("%d of 2 simultaneous refreshes succeeded, want exactly 1", ok)
	}
}