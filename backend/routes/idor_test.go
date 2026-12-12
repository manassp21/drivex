package routes

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/manassp21/drivex/backend/database"
)

type memStore struct {
	mu sync.Mutex
	m  map[string][]byte
}

func (s *memStore) Upload(ctx context.Context, key string, body io.Reader, size int64, contentType string) error {
	b, err := io.ReadAll(body)
	if err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.m[key] = b
	return nil
}

func (s *memStore) Download(ctx context.Context, key string) (io.ReadCloser, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	b, ok := s.m[key]
	if !ok {
		return nil, fmt.Errorf("no such key")
	}
	return io.NopCloser(bytes.NewReader(b)), nil
}

func (s *memStore) Delete(ctx context.Context, key string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.m, key)
	return nil
}

type client struct {
	t     *testing.T
	h     http.Handler
	store *memStore
}

func setup(t *testing.T) client {
	t.Helper()
	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("TEST_DATABASE_URL not set")
	}
	pool, err := pgxpool.New(context.Background(), dsn)
	if err != nil {
		t.Fatalf("db connect: %v", err)
	}
	t.Cleanup(pool.Close)
	database.DB = pool

	noLimit := func(next http.Handler) http.Handler { return next }
		store := &memStore{m: map[string][]byte{}}
	return client{t: t, h: newRouter(store, noLimit, noLimit), store: store}
}

func (c client) do(method, path, token string, body any) *httptest.ResponseRecorder {
	var rdr io.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		rdr = bytes.NewReader(b)
	}
	req := httptest.NewRequest(method, path, rdr)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	rec := httptest.NewRecorder()
	c.h.ServeHTTP(rec, req)
	return rec
}

func (c client) upload(token, folderID string) *httptest.ResponseRecorder {
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	fw, _ := mw.CreateFormFile("file", "hello.txt")
	fw.Write([]byte("hello"))
	if folderID != "" {
		mw.WriteField("folder_id", folderID)
	}
	mw.Close()
	req := httptest.NewRequest("POST", "/api/files", &buf)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	rec := httptest.NewRecorder()
	c.h.ServeHTTP(rec, req)
	return rec
}

var userCounter int64

func (c client) newUser() string {
	c.t.Helper()
	email := fmt.Sprintf("t%d_%d@test.com", time.Now().UnixNano(), atomic.AddInt64(&userCounter, 1))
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
	if out.Token == "" {
		c.t.Fatalf("login returned no token: %s", rec.Body.String())
	}
	return out.Token
}

func mustID(t *testing.T, rec *httptest.ResponseRecorder, wantCode int) string {
	t.Helper()
	if rec.Code != wantCode {
		t.Fatalf("setup call: got %d, want %d (%s)", rec.Code, wantCode, rec.Body.String())
	}
	var v struct {
		ID string `json:"id"`
	}
	json.Unmarshal(rec.Body.Bytes(), &v)
	if v.ID == "" {
		t.Fatalf("no id in response: %s", rec.Body.String())
	}
	return v.ID
}

func TestIDOR(t *testing.T) {
	c := setup(t)
	a, b := c.newUser(), c.newUser()

	fileID := mustID(t, c.upload(a, ""), 201)
	folderID := mustID(t, c.do("POST", "/api/folders", a, map[string]any{"name": "private"}), 201)
	innerID := mustID(t, c.upload(a, folderID), 201)

	cases := []struct {
		name, method, path, token string
		body                      any
		want                      int
	}{
		{"owner reads own file", "GET", "/api/files/" + fileID, a, nil, 200},
		{"B reads A's file", "GET", "/api/files/" + fileID, b, nil, 404},
		{"B downloads A's file", "GET", "/api/files/" + fileID + "/download", b, nil, 404},
		{"B deletes A's file", "DELETE", "/api/files/" + fileID, b, nil, 404},
		{"no token", "GET", "/api/files/" + fileID, "", nil, 401},
		{"B reads A's folder", "GET", "/api/folders/" + folderID, b, nil, 404},
		{"B deletes A's folder", "DELETE", "/api/folders/" + folderID, b, nil, 404},
		{"B plants folder inside A's folder", "POST", "/api/folders", b, map[string]any{"name": "x", "parent_id": folderID}, 404},
		{"garbage id", "GET", "/api/files/not-a-uuid", a, nil, 404},
		{"owner can still make subfolder", "POST", "/api/folders", a, map[string]any{"name": "sub", "parent_id": folderID}, 201},
		{"owner still has file after B's attacks", "GET", "/api/files/" + fileID, a, nil, 200},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if rec := c.do(tc.method, tc.path, tc.token, tc.body); rec.Code != tc.want {
				t.Fatalf("%s %s: got %d, want %d (%s)", tc.method, tc.path, rec.Code, tc.want, rec.Body.String())
			}
		})
	}

	t.Run("B uploads into A's folder", func(t *testing.T) {
		if rec := c.upload(b, folderID); rec.Code != 404 {
			t.Fatalf("got %d, want 404 (%s)", rec.Code, rec.Body.String())
		}
	})

	t.Run("B listing A's folder leaks nothing", func(t *testing.T) {
		rec := c.do("GET", "/api/files?folder_id="+folderID, b, nil)
		if strings.Contains(rec.Body.String(), innerID) {
			t.Fatalf("B can see A's file in listing: %s", rec.Body.String())
		}
	})
}