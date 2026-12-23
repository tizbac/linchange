package httpapi_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestGanttChartsSharingAndCollisionHandling(t *testing.T) {
	db := testMigratedDB(t)
	srv := newServer(t, db)
	_, admin := seedAdmin(t, srv, db)
	alice := mailUser(t, srv, db, "alice@example.com")
	bob := mailUser(t, srv, db, "bob@example.com")
	carol := mailUser(t, srv, db, "carol@example.com")
	mailUser(t, srv, db, "dave@outside.test")

	code, wg := do(t, srv, http.MethodPost, "/api/v1/admin/workgroups",
		map[string]any{"name": "Gantt Org", "domain": "example.com"}, admin)
	if code != http.StatusCreated {
		t.Fatalf("creating organization = %d %v", code, wg)
	}
	wgID := num(wg, "id")
	code, group := do(t, srv, http.MethodPost, fmt.Sprintf("/api/v1/admin/workgroups/%d/groups", wgID),
		map[string]any{"name": "Team"}, admin)
	if code != http.StatusCreated {
		t.Fatalf("creating group = %d %v", code, group)
	}
	groupID := num(group, "id")
	code, _ = do(t, srv, http.MethodPost,
		fmt.Sprintf("/api/v1/admin/workgroups/%d/groups/%d/members", wgID, groupID),
		map[string]any{"address": "carol@example.com"}, admin)
	if code != http.StatusNoContent {
		t.Fatalf("adding carol to group = %d", code)
	}

	data := map[string]any{
		"data": []map[string]any{
			{"id": 1, "text": "Plan", "start_date": "2026-12-24 09:00", "duration": 3, "progress": 0.2},
		},
		"links": []any{},
	}
	code, chart := do(t, srv, http.MethodPost, "/api/v1/gantt/charts",
		map[string]any{"name": "Launch", "data": data}, alice)
	if code != http.StatusCreated {
		t.Fatalf("creating chart = %d %v", code, chart)
	}
	id := num(chart, "id")
	if rev := num(chart, "revision"); rev != 1 {
		t.Errorf("initial revision = %d, want 1", rev)
	}
	if chart["canWrite"] != true || chart["accessLevel"] != "owner" {
		t.Errorf("owner chart = %v", chart)
	}

	// Names are unique per owner, like Files.
	code, _ = do(t, srv, http.MethodPost, "/api/v1/gantt/charts",
		map[string]any{"name": "Launch", "data": data}, alice)
	if code != http.StatusConflict {
		t.Errorf("duplicate chart name = %d, want 409", code)
	}

	// Unshared users cannot see it.
	code, _ = do(t, srv, http.MethodGet, fmt.Sprintf("/api/v1/gantt/charts/%d", id), nil, bob)
	if code != http.StatusNotFound {
		t.Errorf("unshared chart = %d, want 404", code)
	}
	// Share with Bob for write and Carol via the group for read.
	code, chart = do(t, srv, http.MethodPost, fmt.Sprintf("/api/v1/gantt/charts/%d/shares", id),
		map[string]any{"subjectKind": "user", "address": "bob@example.com", "level": "write"}, alice)
	if code != http.StatusOK {
		t.Fatalf("sharing with bob = %d %v", code, chart)
	}
	code, chart = do(t, srv, http.MethodPost, fmt.Sprintf("/api/v1/gantt/charts/%d/shares", id),
		map[string]any{"subjectKind": "group", "groupId": groupID, "level": "read"}, alice)
	if code != http.StatusOK {
		t.Fatalf("sharing with group = %d %v", code, chart)
	}
	// Sharing with an outsider is refused.
	code, _ = do(t, srv, http.MethodPost, fmt.Sprintf("/api/v1/gantt/charts/%d/shares", id),
		map[string]any{"subjectKind": "user", "address": "dave@outside.test", "level": "read"}, alice)
	if code != http.StatusBadRequest {
		t.Errorf("sharing with outsider = %d, want 400", code)
	}

	// Bob can edit. Saving with a stale revision is a 412 carrying the current
	// chart, and with a current revision the revision advances.
	code, bobView := do(t, srv, http.MethodGet, fmt.Sprintf("/api/v1/gantt/charts/%d", id), nil, bob)
	if code != http.StatusOK || bobView["canWrite"] != true {
		t.Fatalf("bob view = %d %v", code, bobView)
	}
	code, conflict := do(t, srv, http.MethodPut, fmt.Sprintf("/api/v1/gantt/charts/%d", id),
		map[string]any{"name": "Launch", "data": data},
		mergeHeaders(bob, map[string]string{"If-Match": `"99"`}))
	if code != http.StatusPreconditionFailed || conflict["conflict"] != true {
		t.Fatalf("stale save = %d %v, want 412 conflict", code, conflict)
	}
	current, _ := conflict["current"].(map[string]any)
	if num(current, "revision") != 1 {
		t.Errorf("conflict current revision = %v", current["revision"])
	}
	newData := map[string]any{
		"data": []map[string]any{
			{"id": 1, "text": "Plan", "start_date": "2026-12-24 09:00", "duration": 5, "progress": 0.5},
		},
		"links": []any{},
	}
	code, saved := do(t, srv, http.MethodPut, fmt.Sprintf("/api/v1/gantt/charts/%d", id),
		map[string]any{"name": "Launch", "data": newData},
		mergeHeaders(bob, map[string]string{"If-Match": `"1"`}))
	if code != http.StatusOK || num(saved, "revision") != 2 {
		t.Fatalf("valid save = %d %v, want revision 2", code, saved)
	}
	// Alice's stale revision is refused.
	code, _ = do(t, srv, http.MethodPut, fmt.Sprintf("/api/v1/gantt/charts/%d", id),
		map[string]any{"name": "Launch", "data": data},
		mergeHeaders(alice, map[string]string{"If-Match": `"1"`}))
	if code != http.StatusPreconditionFailed {
		t.Errorf("alice stale save = %d, want 412", code)
	}
	// Read share can view but not save; cannot change shares either.
	code, carolView := do(t, srv, http.MethodGet, fmt.Sprintf("/api/v1/gantt/charts/%d", id), nil, carol)
	if code != http.StatusOK || carolView["canWrite"] != false {
		t.Fatalf("carol view = %d %v", code, carolView)
	}
	code, _ = do(t, srv, http.MethodPut, fmt.Sprintf("/api/v1/gantt/charts/%d", id),
		map[string]any{"name": "Launch", "data": data}, carol)
	if code != http.StatusForbidden {
		t.Errorf("read-only user save = %d, want 403", code)
	}
	code, _ = do(t, srv, http.MethodPost, fmt.Sprintf("/api/v1/gantt/charts/%d/shares", id),
		map[string]any{"subjectKind": "user", "address": "dave@outside.test", "level": "read"}, carol)
	if code != http.StatusForbidden {
		t.Errorf("read-only user sharing = %d, want 403", code)
	}
	// Bob cannot delete; Alice can.
	code, _ = do(t, srv, http.MethodDelete, fmt.Sprintf("/api/v1/gantt/charts/%d", id), nil, bob)
	if code != http.StatusForbidden {
		t.Errorf("write user delete = %d, want 403", code)
	}
	// Renaming to a colliding name is a 409.
	code, other := do(t, srv, http.MethodPost, "/api/v1/gantt/charts",
		map[string]any{"name": "Other", "data": data}, alice)
	if code != http.StatusCreated {
		t.Fatalf("second chart = %d %v", code, other)
	}
	code, _ = do(t, srv, http.MethodPut, fmt.Sprintf("/api/v1/gantt/charts/%d", id),
		map[string]any{"name": "Other", "data": newData}, alice)
	if code != http.StatusConflict {
		t.Errorf("rename collision = %d, want 409", code)
	}
	code, _ = do(t, srv, http.MethodDelete, fmt.Sprintf("/api/v1/gantt/charts/%d", id), nil, alice)
	if code != http.StatusNoContent {
		t.Errorf("owner delete = %d, want 204", code)
	}
}

func mergeHeaders(base map[string]string, extra map[string]string) map[string]string {
	out := map[string]string{}
	for k, v := range base {
		out[k] = v
	}
	for k, v := range extra {
		out[k] = v
	}
	return out
}

func TestLinganttFileInDrive(t *testing.T) {
	db := testMigratedDB(t)
	srv := newServer(t, db)
	alice := mailUser(t, srv, db, "alice@example.com")

	code, home := do(t, srv, http.MethodGet, "/api/v1/files/", nil, alice)
	if code != http.StatusOK {
		t.Fatalf("drive home = %d %v", code, home)
	}
	rootID := num(home["folder"].(map[string]any), "id")

	doc := `{"format":"lingantt","version":1,"savedAt":"2026-12-23T00:00:00Z","data":{"data":[` +
		`{"id":1,"text":"Plan","start_date":"2026-12-24 09:00","duration":3,"progress":0.2}],"links":[]}}`
	code, uploaded := uploadDrive(t, srv, rootID, "Roadmap.lingantt", doc, alice)
	if code != http.StatusCreated {
		t.Fatalf("upload .lingantt = %d %v", code, uploaded)
	}
	if uploaded["gantt_file"] != true {
		t.Errorf("uploaded .lingantt is not flagged as a Gantt file: %v", uploaded)
	}
	fileID := num(uploaded, "id")

	code, meta := do(t, srv, http.MethodGet, fmt.Sprintf("/api/v1/files/files/%d", fileID), nil, alice)
	if code != http.StatusOK || meta["gantt_file"] != true || meta["can_write"] != true {
		t.Fatalf("file metadata = %d %v", code, meta)
	}
	sha := str(meta, "sha256")
	if sha == "" {
		t.Fatalf("file metadata has no revision: %v", meta)
	}

	put := func(body, ifMatch string) (int, map[string]any) {
		req := httptest.NewRequest(http.MethodPut,
			fmt.Sprintf("/api/v1/files/files/%d/content", fileID), strings.NewReader(body))
		req.Header.Set("Content-Type", "application/vnd.linchange.gantt+json")
		if ifMatch != "" {
			req.Header.Set("If-Match", `"`+ifMatch+`"`)
		}
		for k, v := range alice {
			req.Header.Set(k, v)
		}
		rr := httptest.NewRecorder()
		srv.Handler().ServeHTTP(rr, req)
		var out map[string]any
		_ = json.NewDecoder(rr.Body).Decode(&out)
		return rr.Code, out
	}

	newDoc := strings.Replace(doc, `"duration":3`, `"duration":7`, 1)
	code, conflict := put(newDoc, "0000000000000000000000000000000000000000000000000000000000000000")
	if code != http.StatusPreconditionFailed || conflict["conflict"] != true {
		t.Fatalf("stale .lingantt save = %d %v, want 412 conflict", code, conflict)
	}
	code, saved := put(newDoc, sha)
	if code != http.StatusOK || saved["sha256"] == sha || saved["gantt_file"] != true {
		t.Fatalf("valid .lingantt save = %d %v", code, saved)
	}
}
