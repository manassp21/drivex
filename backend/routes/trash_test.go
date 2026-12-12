package routes

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/manassp21/drivex/backend/database"
)

type trashEntry struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	Type string `json:"type"`
}

func (c client) trash(token string) []trashEntry {
	c.t.Helper()
	rec := c.do("GET", "/api/trash", token, nil)
	if rec.Code != 200 {
		c.t.Fatalf("GET /api/trash: %d %s", rec.Code, rec.Body.String())
	}
	var items []trashEntry
	if err := json.Unmarshal(rec.Body.Bytes(), &items); err != nil {
		c.t.Fatalf("bad trash json: %v (%s)", err, rec.Body.String())
	}
	return items
}

func hasTrash(items []trashEntry, id string) bool {
	for _, it := range items {
		if it.ID == id {
			return true
		}
	}
	return false
}

func (c client) blobCount() int {
	c.store.mu.Lock()
	defer c.store.mu.Unlock()
	return len(c.store.m)
}

func TestFileSoftDeleteAndRestore(t *testing.T) {
	c := setup(t)
	a := c.newUser()
	id := mustID(t, c.upload(a, ""), 201)

	if rec := c.do("DELETE", "/api/files/"+id, a, nil); rec.Code != 204 {
		t.Fatalf("delete: %d", rec.Code)
	}
	if rec := c.do("GET", "/api/files/"+id, a, nil); rec.Code != 404 {
		t.Errorf("trashed file still readable: %d", rec.Code)
	}
	if rec := c.do("GET", "/api/files/"+id+"/download", a, nil); rec.Code != 404 {
		t.Errorf("trashed file still downloadable: %d", rec.Code)
	}
	if !hasTrash(c.trash(a), id) {
		t.Error("deleted file missing from trash")
	}
	if c.blobCount() != 1 {
		t.Errorf("blob must survive a soft delete, have %d", c.blobCount())
	}
	if rec := c.do("DELETE", "/api/files/"+id, a, nil); rec.Code != 404 {
		t.Errorf("deleting a trashed file again: %d, want 404", rec.Code)
	}

	if rec := c.do("POST", "/api/files/"+id+"/restore", a, nil); rec.Code != 204 {
		t.Fatalf("restore: %d", rec.Code)
	}
	if rec := c.do("GET", "/api/files/"+id, a, nil); rec.Code != 200 {
		t.Errorf("restored file not readable: %d", rec.Code)
	}
	if hasTrash(c.trash(a), id) {
		t.Error("restored file still in trash")
	}
	if rec := c.do("POST", "/api/files/"+id+"/restore", a, nil); rec.Code != 404 {
		t.Errorf("restoring a live file: %d, want 404", rec.Code)
	}
}

func TestFolderRestoreBringsBackSubtree(t *testing.T) {
	c := setup(t)
	a := c.newUser()
	top := mustID(t, c.do("POST", "/api/folders", a, map[string]any{"name": "top"}), 201)
	sub := mustID(t, c.do("POST", "/api/folders", a, map[string]any{"name": "sub", "parent_id": top}), 201)
	f1 := mustID(t, c.upload(a, top), 201)
	f2 := mustID(t, c.upload(a, sub), 201)

	if rec := c.do("DELETE", "/api/folders/"+top, a, nil); rec.Code != 204 {
		t.Fatalf("delete folder: %d", rec.Code)
	}
	items := c.trash(a)
	if !hasTrash(items, top) {
		t.Fatal("folder missing from trash")
	}
	for _, hidden := range []string{sub, f1, f2} {
		if hasTrash(items, hidden) {
			t.Errorf("%s should be hidden under the trashed folder", hidden)
		}
	}

	if rec := c.do("POST", "/api/folders/"+top+"/restore", a, nil); rec.Code != 204 {
		t.Fatalf("restore folder: %d", rec.Code)
	}
	for _, p := range []string{"/api/folders/" + top, "/api/folders/" + sub, "/api/files/" + f1, "/api/files/" + f2} {
		if rec := c.do("GET", p, a, nil); rec.Code != 200 {
			t.Errorf("GET %s after restore: %d, want 200", p, rec.Code)
		}
	}
	if len(c.trash(a)) != 0 {
		t.Error("trash should be empty after restore")
	}
}

func TestRestoreFileWhoseFolderIsStillTrashed(t *testing.T) {
	c := setup(t)
	a := c.newUser()
	folder := mustID(t, c.do("POST", "/api/folders", a, map[string]any{"name": "f"}), 201)
	file := mustID(t, c.upload(a, folder), 201)

	c.do("DELETE", "/api/files/"+file, a, nil)
	time.Sleep(10 * time.Millisecond) // make the two deleted_at values differ
	c.do("DELETE", "/api/folders/"+folder, a, nil)

	items := c.trash(a)
	if !hasTrash(items, file) || !hasTrash(items, folder) {
		t.Fatalf("both should be top-level trash items: %+v", items)
	}
	if rec := c.do("POST", "/api/files/"+file+"/restore", a, nil); rec.Code != 204 {
		t.Fatalf("restore: %d", rec.Code)
	}
	rec := c.do("GET", "/api/files?x=1", a, nil) // root listing
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), file) {
		t.Errorf("file should reappear at the root: %s", rec.Body.String())
	}
}

func TestPurgeForever(t *testing.T) {
	c := setup(t)
	a := c.newUser()
	live := mustID(t, c.upload(a, ""), 201)
	gone := mustID(t, c.upload(a, ""), 201)

	if rec := c.do("DELETE", "/api/trash/files/"+live, a, nil); rec.Code != 404 {
		t.Errorf("purging a non-trashed file: %d, want 404", rec.Code)
	}
	c.do("DELETE", "/api/files/"+gone, a, nil)
	if rec := c.do("DELETE", "/api/trash/files/"+gone, a, nil); rec.Code != 204 {
		t.Fatalf("purge: %d", rec.Code)
	}
	if c.blobCount() != 1 {
		t.Errorf("purged blob must be removed, have %d blobs", c.blobCount())
	}
	if rec := c.do("POST", "/api/files/"+gone+"/restore", a, nil); rec.Code != 404 {
		t.Errorf("restore after purge: %d, want 404", rec.Code)
	}
	if rec := c.do("GET", "/api/files/"+live, a, nil); rec.Code != 200 {
		t.Errorf("live file must survive: %d", rec.Code)
	}
}

func TestEmptyTrash(t *testing.T) {
	c := setup(t)
	a := c.newUser()
	folder := mustID(t, c.do("POST", "/api/folders", a, map[string]any{"name": "f"}), 201)
	c.upload(a, folder)
	file := mustID(t, c.upload(a, ""), 201)
	c.do("DELETE", "/api/folders/"+folder, a, nil)
	c.do("DELETE", "/api/files/"+file, a, nil)

	if rec := c.do("DELETE", "/api/trash", a, nil); rec.Code != 204 {
		t.Fatalf("empty trash: %d", rec.Code)
	}
	if len(c.trash(a)) != 0 {
		t.Error("trash not empty")
	}
	if c.blobCount() != 0 {
		t.Errorf("all blobs should be gone, have %d", c.blobCount())
	}
}

func TestTrashIsolation(t *testing.T) {
	c := setup(t)
	a, b := c.newUser(), c.newUser()
	file := mustID(t, c.upload(a, ""), 201)
	folder := mustID(t, c.do("POST", "/api/folders", a, map[string]any{"name": "f"}), 201)
	c.do("DELETE", "/api/files/"+file, a, nil)
	c.do("DELETE", "/api/folders/"+folder, a, nil)

	if len(c.trash(b)) != 0 {
		t.Error("B can see A's trash")
	}
	for _, tc := range []struct{ method, path string }{
		{"POST", "/api/files/" + file + "/restore"},
		{"POST", "/api/folders/" + folder + "/restore"},
		{"DELETE", "/api/trash/files/" + file},
		{"DELETE", "/api/trash/folders/" + folder},
	} {
		if rec := c.do(tc.method, tc.path, b, nil); rec.Code != 404 {
			t.Errorf("B %s %s: %d, want 404", tc.method, tc.path, rec.Code)
		}
	}
	if rec := c.do("GET", "/api/trash", "", nil); rec.Code != 401 {
		t.Errorf("trash without a token: %d, want 401", rec.Code)
	}
	if !hasTrash(c.trash(a), file) || !hasTrash(c.trash(a), folder) {
		t.Error("A's trash was altered by B")
	}
}

func TestPurgeExpired(t *testing.T) {
	c := setup(t)
	a := c.newUser()
	ctx := context.Background()
	retention := 30 * 24 * time.Hour

	oldFile := mustID(t, c.upload(a, ""), 201)
	newFile := mustID(t, c.upload(a, ""), 201)
	folder := mustID(t, c.do("POST", "/api/folders", a, map[string]any{"name": "old"}), 201)
	inFolder := mustID(t, c.upload(a, folder), 201)
	c.do("DELETE", "/api/files/"+oldFile, a, nil)
	c.do("DELETE", "/api/files/"+newFile, a, nil)
	c.do("DELETE", "/api/folders/"+folder, a, nil)

	for _, x := range []struct{ q, id string }{
		{"UPDATE files SET deleted_at = now() - interval '31 days' WHERE id = $1", oldFile},
		{"UPDATE files SET deleted_at = now() - interval '31 days' WHERE id = $1", inFolder},
		{"UPDATE folders SET deleted_at = now() - interval '31 days' WHERE id = $1", folder},
	} {
		if _, err := database.DB.Exec(ctx, x.q, x.id); err != nil {
			t.Fatal(err)
		}
	}

	files, folders, err := database.PurgeExpired(ctx, c.store, retention)
	if err != nil {
		t.Fatal(err)
	}
	if files != 2 || folders != 1 {
		t.Errorf("purged %d files, %d folders; want 2 and 1", files, folders)
	}
	if c.blobCount() != 1 {
		t.Errorf("only the recent file's blob should remain, have %d", c.blobCount())
	}
	items := c.trash(a)
	if !hasTrash(items, newFile) || hasTrash(items, oldFile) || hasTrash(items, folder) {
		t.Errorf("unexpected trash after purge: %+v", items)
	}
}