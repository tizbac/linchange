package httpapi_test

import (
	"fmt"
	"net/http"
	"testing"
)

func pollRun(t *testing.T, poll map[string]any, idx int) map[string]any {
	t.Helper()
	runs, _ := poll["runs"].([]any)
	if idx >= len(runs) {
		t.Fatalf("run %d missing in %v", idx, poll["runs"])
	}
	r, _ := runs[idx].(map[string]any)
	return r
}

func pollOptions(t *testing.T, run map[string]any) []map[string]any {
	t.Helper()
	raw, _ := run["options"].([]any)
	out := make([]map[string]any, 0, len(raw))
	for _, item := range raw {
		m, _ := item.(map[string]any)
		out = append(out, m)
	}
	return out
}

func TestPollsRegularAnonymousSharingAndNotifications(t *testing.T) {
	db := testMigratedDB(t)
	srv := newServer(t, db)
	_, admin := seedAdmin(t, srv, db)
	alice := mailUser(t, srv, db, "alice@example.com")
	bob := mailUser(t, srv, db, "bob@example.com")
	carol := mailUser(t, srv, db, "carol@example.com")
	mailUser(t, srv, db, "dave@outside.test")

	code, wg := do(t, srv, http.MethodPost, "/api/v1/admin/workgroups",
		map[string]any{"name": "Polls Org", "domain": "example.com"}, admin)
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
		map[string]any{"address": "bob@example.com"}, admin)
	if code != http.StatusNoContent {
		t.Fatalf("adding bob to group = %d", code)
	}

	// A regular single-choice poll with a run.
	code, poll := do(t, srv, http.MethodPost, "/api/v1/polls", map[string]any{
		"title": "Lunch", "description": "Where?", "allowMultiple": false,
		"runs": []map[string]any{{"title": "Week 1", "options": []string{"Pizza", "Sushi"}}},
	}, alice)
	if code != http.StatusCreated {
		t.Fatalf("creating poll = %d %v", code, poll)
	}
	pollID := num(poll, "id")
	run1 := pollRun(t, poll, 0)
	run1ID := num(run1, "id")
	opts1 := pollOptions(t, run1)

	// Only invited/shared users can see it before sharing.
	code, _ = do(t, srv, http.MethodGet, fmt.Sprintf("/api/v1/polls/%d", pollID), nil, bob)
	if code != http.StatusNotFound {
		t.Errorf("unshared poll view = %d, want 404", code)
	}
	// Sharing with a group notifies its members.
	code, poll = do(t, srv, http.MethodPost, fmt.Sprintf("/api/v1/polls/%d/shares", pollID),
		map[string]any{"subjectKind": "group", "groupId": groupID}, alice)
	if code != http.StatusOK {
		t.Fatalf("sharing poll with group = %d %v", code, poll)
	}
	// Bob has a poll invitation notification.
	code, notifs := do(t, srv, http.MethodGet, "/api/v1/notifications/", nil, bob)
	if code != http.StatusOK {
		t.Fatalf("listing notifications = %d %v", code, notifs)
	}
	list, _ := notifs["notifications"].([]any)
	if len(list) != 1 {
		t.Fatalf("bob notifications = %v, want one poll invite", notifs)
	}
	n0 := list[0].(map[string]any)
	if n0["kind"] != "poll_invite" || str(n0, "link") != fmt.Sprintf("/apps/polls/%d", pollID) {
		t.Errorf("poll invite notification = %v", n0)
	}
	notifID := num(n0, "id")
	// Mark read, delete, and read-all work and are owner-scoped.
	code, _ = do(t, srv, http.MethodPost, fmt.Sprintf("/api/v1/notifications/%d/read", notifID), nil, bob)
	if code != http.StatusNoContent {
		t.Errorf("mark read = %d, want 204", code)
	}
	code, notifs = do(t, srv, http.MethodGet, "/api/v1/notifications/", nil, bob)
	if unread, _ := notifs["unread"].(float64); unread != 0 {
		t.Errorf("unread after mark read = %v, want 0", notifs["unread"])
	}
	code, _ = do(t, srv, http.MethodDelete, fmt.Sprintf("/api/v1/notifications/%d", notifID), nil, carol)
	if code != http.StatusNotFound {
		t.Errorf("deleting someone else's notification = %d, want 404", code)
	}
	code, _ = do(t, srv, http.MethodDelete, fmt.Sprintf("/api/v1/notifications/%d", notifID), nil, bob)
	if code != http.StatusNoContent {
		t.Errorf("delete notification = %d, want 204", code)
	}

	// Bob is in the organization and shared, so he can vote once.
	code, poll = do(t, srv, http.MethodPost,
		fmt.Sprintf("/api/v1/polls/%d/runs/%d/vote", pollID, run1ID),
		map[string]any{"optionIds": []int64{num(opts1[0], "id")}}, bob)
	if code != http.StatusOK {
		t.Fatalf("bob voting = %d %v", code, poll)
	}
	runAfter := pollRun(t, poll, 0)
	if voted, _ := runAfter["voted"].(bool); !voted {
		t.Errorf("run voted = false after voting: %v", runAfter)
	}
	mv, _ := runAfter["myVotes"].([]any)
	if len(mv) != 1 || int64(mv[0].(float64)) != num(opts1[0], "id") {
		t.Errorf("regular myVotes = %v, want the chosen option", runAfter["myVotes"])
	}
	if int64(pollOptions(t, runAfter)[0]["votes"].(float64)) != 1 {
		t.Errorf("option count not incremented: %v", runAfter["options"])
	}
	// Second vote in the same run is refused.
	code, _ = do(t, srv, http.MethodPost,
		fmt.Sprintf("/api/v1/polls/%d/runs/%d/vote", pollID, run1ID),
		map[string]any{"optionIds": []int64{num(opts1[1], "id")}}, bob)
	if code != http.StatusConflict {
		t.Errorf("second vote = %d, want 409", code)
	}
	// Single-choice rejects two options.
	code, poll = do(t, srv, http.MethodPost,
		fmt.Sprintf("/api/v1/polls/%d/shares", pollID),
		map[string]any{"subjectKind": "user", "address": "carol@example.com"}, alice)
	if code != http.StatusOK {
		t.Fatalf("sharing poll with carol = %d", code)
	}
	code, _ = do(t, srv, http.MethodPost,
		fmt.Sprintf("/api/v1/polls/%d/runs/%d/vote", pollID, run1ID),
		map[string]any{"optionIds": []int64{num(opts1[0], "id"), num(opts1[1], "id")}}, carol)
	if code != http.StatusBadRequest {
		t.Errorf("two choices on single-choice = %d, want 400", code)
	}
	// Shared user can view results.
	code, viewed := do(t, srv, http.MethodGet, fmt.Sprintf("/api/v1/polls/%d", pollID), nil, bob)
	if code != http.StatusOK {
		t.Fatalf("bob viewing poll = %d %v", code, viewed)
	}
	if len(pollOptions(t, pollRun(t, viewed, 0))) != 2 {
		t.Errorf("viewed poll options = %v", viewed)
	}
	// A member of the organization who is not shared cannot access or vote.
	code, _ = do(t, srv, http.MethodPost,
		fmt.Sprintf("/api/v1/polls/%d/runs/%d/vote", pollID, run1ID),
		map[string]any{"optionIds": []int64{num(opts1[1], "id")}}, mailUser(t, srv, db, "erin@example.com"))
	if code != http.StatusNotFound {
		t.Errorf("unshared org user vote = %d, want 404", code)
	}
	// Sharing with a user outside the organization is refused.
	code, _ = do(t, srv, http.MethodPost, fmt.Sprintf("/api/v1/polls/%d/shares", pollID),
		map[string]any{"subjectKind": "user", "address": "dave@outside.test"}, alice)
	if code != http.StatusBadRequest {
		t.Errorf("sharing with outside user = %d, want 400", code)
	}

	// Add another run after votes: each run votes once, independently.
	code, poll = do(t, srv, http.MethodPost, fmt.Sprintf("/api/v1/polls/%d/runs", pollID),
		map[string]any{"title": "Week 2", "options": []string{"Tacos", "Salad"}}, alice)
	if code != http.StatusCreated {
		t.Fatalf("adding run = %d %v", code, poll)
	}
	run2 := pollRun(t, poll, 1)
	code, _ = do(t, srv, http.MethodPost,
		fmt.Sprintf("/api/v1/polls/%d/runs/%d/vote", pollID, num(run2, "id")),
		map[string]any{"optionIds": []int64{num(pollOptions(t, run2)[0], "id")}}, bob)
	if code != http.StatusOK {
		t.Errorf("bob voting in second run = %d, want 200", code)
	}

	// Multiple-choice settings and cap.
	code, multi := do(t, srv, http.MethodPost, "/api/v1/polls", map[string]any{
		"title": "Topics", "allowMultiple": true, "maxChoices": 2,
		"runs": []map[string]any{{"title": "Pick up to two", "options": []string{"A", "B", "C"}}},
	}, alice)
	if code != http.StatusCreated {
		t.Fatalf("creating multi poll = %d %v", code, multi)
	}
	multiID := num(multi, "id")
	multiRun := pollRun(t, multi, 0)
	multiOpts := pollOptions(t, multiRun)
	code, _ = do(t, srv, http.MethodPost, fmt.Sprintf("/api/v1/polls/%d/shares", multiID),
		map[string]any{"subjectKind": "user", "address": "bob@example.com"}, alice)
	if code != http.StatusOK {
		t.Fatalf("sharing multi with bob = %d", code)
	}
	code, _ = do(t, srv, http.MethodPost,
		fmt.Sprintf("/api/v1/polls/%d/runs/%d/vote", multiID, num(multiRun, "id")),
		map[string]any{"optionIds": []int64{num(multiOpts[0], "id"), num(multiOpts[1], "id"), num(multiOpts[2], "id")}}, bob)
	if code != http.StatusBadRequest {
		t.Errorf("over maxChoices = %d, want 400", code)
	}
	code, multi = do(t, srv, http.MethodPost,
		fmt.Sprintf("/api/v1/polls/%d/runs/%d/vote", multiID, num(multiRun, "id")),
		map[string]any{"optionIds": []int64{num(multiOpts[0], "id"), num(multiOpts[1], "id")}}, bob)
	if code != http.StatusOK {
		t.Fatalf("valid multiple vote = %d %v", code, multi)
	}
	if len(pollRun(t, multi, 0)["myVotes"].([]any)) != 2 {
		t.Errorf("multiple myVotes = %v", pollRun(t, multi, 0)["myVotes"])
	}

	// Anonymous poll: counters increment and participation is recorded, but no
	// voter-to-option row is stored and no myVotes is ever returned.
	code, anon := do(t, srv, http.MethodPost, "/api/v1/polls", map[string]any{
		"title": "Secret ballot", "anonymous": true,
		"runs": []map[string]any{{"title": "Now", "options": []string{"Yes", "No"}}},
	}, alice)
	if code != http.StatusCreated {
		t.Fatalf("creating anonymous poll = %d %v", code, anon)
	}
	anonID := num(anon, "id")
	anonRun := pollRun(t, anon, 0)
	anonRunID := num(anonRun, "id")
	anonOpts := pollOptions(t, anonRun)
	code, _ = do(t, srv, http.MethodPost, fmt.Sprintf("/api/v1/polls/%d/shares", anonID),
		map[string]any{"subjectKind": "user", "address": "bob@example.com"}, alice)
	if code != http.StatusOK {
		t.Fatalf("sharing anonymous poll = %d", code)
	}
	code, anonAfter := do(t, srv, http.MethodPost,
		fmt.Sprintf("/api/v1/polls/%d/runs/%d/vote", anonID, anonRunID),
		map[string]any{"optionIds": []int64{num(anonOpts[1], "id")}}, bob)
	if code != http.StatusOK {
		t.Fatalf("anonymous vote = %d %v", code, anonAfter)
	}
	anonRunAfter := pollRun(t, anonAfter, 0)
	if voted, _ := anonRunAfter["voted"].(bool); !voted {
		t.Errorf("anonymous run should report voted=true")
	}
	if _, leaked := anonRunAfter["myVotes"]; leaked {
		t.Errorf("anonymous vote response leaks myVotes: %v", anonRunAfter)
	}
	if int64(pollOptions(t, anonRunAfter)[1]["votes"].(float64)) != 1 {
		t.Errorf("anonymous counter = %v, want 1", anonRunAfter["options"])
	}
	var mapped int
	if err := db.Get(&mapped, `SELECT count(*) FROM poll_votes WHERE run_id = $1`, anonRunID); err != nil {
		t.Fatal(err)
	}
	if mapped != 0 {
		t.Errorf("anonymous poll stored %d voter-option rows, want 0", mapped)
	}
	var voters int
	if err := db.Get(&voters, `SELECT count(*) FROM poll_run_voters WHERE run_id = $1`, anonRunID); err != nil {
		t.Fatal(err)
	}
	if voters != 1 {
		t.Errorf("anonymous participation rows = %d, want 1", voters)
	}
	code, anonView := do(t, srv, http.MethodGet, fmt.Sprintf("/api/v1/polls/%d", anonID), nil, bob)
	if code != http.StatusOK {
		t.Fatalf("bob viewing anonymous poll = %d %v", code, anonView)
	}
	if _, leaked := pollRun(t, anonView, 0)["myVotes"]; leaked {
		t.Errorf("anonymous poll view leaks myVotes after vote: %v", anonView)
	}
	code, _ = do(t, srv, http.MethodPost,
		fmt.Sprintf("/api/v1/polls/%d/runs/%d/vote", anonID, anonRunID),
		map[string]any{"optionIds": []int64{num(anonOpts[0], "id")}}, bob)
	if code != http.StatusConflict {
		t.Errorf("second anonymous vote = %d, want 409", code)
	}
	// Owner also sees results but no per-user choices for anonymous.
	code, ownerView := do(t, srv, http.MethodGet, fmt.Sprintf("/api/v1/polls/%d", anonID), nil, alice)
	if code != http.StatusOK {
		t.Fatalf("owner anonymous view = %d", code)
	}
	if int64(pollOptions(t, pollRun(t, ownerView, 0))[1]["votes"].(float64)) != 1 {
		t.Errorf("owner anonymous result counts = %v", ownerView)
	}

	// The creator can delete the poll; another user cannot.
	code, _ = do(t, srv, http.MethodDelete, fmt.Sprintf("/api/v1/polls/%d", pollID), nil, bob)
	if code != http.StatusForbidden {
		t.Errorf("shared user deleting poll = %d, want 403", code)
	}
	code, _ = do(t, srv, http.MethodDelete, fmt.Sprintf("/api/v1/polls/%d", pollID), nil, alice)
	if code != http.StatusNoContent {
		t.Errorf("owner deleting poll = %d, want 204", code)
	}

	// Limits: an excessive run is refused.
	many := make([]string, 60)
	for i := range many {
		many[i] = fmt.Sprintf("Option %d", i)
	}
	code, _ = do(t, srv, http.MethodPost, fmt.Sprintf("/api/v1/polls/%d/runs", multiID),
		map[string]any{"title": "Too many", "options": many}, alice)
	if code != http.StatusBadRequest {
		t.Errorf("run with 60 options = %d, want 400", code)
	}
	// Notifications mark-all-read.
	code, _ = do(t, srv, http.MethodPost, "/api/v1/notifications/read-all", nil, bob)
	if code != http.StatusNoContent {
		t.Errorf("read-all = %d, want 204", code)
	}
}
