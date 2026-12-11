package routes

import (
	"strings"
	"testing"
)

func TestDeleteFolderHidesWholeSubtree(t *testing.T) {
	c := setup(t)
	a := c.newUser()

	top := mustID(t, c.do("POST", "/api/folders", a, map[string]any{"name": "top"}), 201)
	sub := mustID(t, c.do("POST", "/api/folders", a, map[string]any{"name": "sub", "parent_id": top}), 201)
	f1 := mustID(t, c.upload(a, top), 201)
	f2 := mustID(t, c.upload(a, sub), 201)
	keep := mustID(t, c.upload(a, ""), 201)

	if rec := c.do("DELETE", "/api/folders/"+top, a, nil); rec.Code != 204 {
		t.Fatalf("delete folder: got %d, want 204 (%s)", rec.Code, rec.Body.String())
	}

	for _, p := range []string{
		"/api/folders/" + top,
		"/api/folders/" + sub,
		"/api/files/" + f1,
		"/api/files/" + f2,
		"/api/files/" + f1 + "/download",
	} {
		if rec := c.do("GET", p, a, nil); rec.Code != 404 {
			t.Errorf("GET %s after folder delete: got %d, want 404", p, rec.Code)
		}
	}

	if rec := c.do("GET", "/api/files/"+keep, a, nil); rec.Code != 200 {
		t.Errorf("unrelated file must survive: got %d", rec.Code)
	}
	if rec := c.do("GET", "/api/folders", a, nil); strings.Contains(rec.Body.String(), top) {
		t.Errorf("deleted folder still listed at root: %s", rec.Body.String())
	}
	if rec := c.do("POST", "/api/folders", a, map[string]any{"name": "x", "parent_id": top}); rec.Code != 404 {
		t.Errorf("creating a folder inside a deleted folder: got %d, want 404", rec.Code)
	}
	if rec := c.upload(a, top); rec.Code != 404 {
		t.Errorf("uploading into a deleted folder: got %d, want 404", rec.Code)
	}
	if rec := c.do("DELETE", "/api/folders/"+top, a, nil); rec.Code != 404 {
		t.Errorf("deleting twice: got %d, want 404", rec.Code)
	}
}