package httpapi_test

import (
	"archive/zip"
	"bytes"
	"encoding/csv"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/linchange/linchange/internal/auth/captcha"
	"github.com/linchange/linchange/internal/httpapi"
)

func formFieldByName(t *testing.T, form map[string]any, name string) map[string]any {
	t.Helper()
	fields, _ := form["fields"].([]any)
	for _, raw := range fields {
		f, _ := raw.(map[string]any)
		if str(f, "name") == name {
			return f
		}
	}
	t.Fatalf("field %q not found in %v", name, form["fields"])
	return nil
}

func downloadFile(t *testing.T, srv *httpapi.Server, fileID int64, headers map[string]string) []byte {
	t.Helper()
	rr := rawRequest(t, srv, fmt.Sprintf("/api/v1/files/files/%d/download", fileID), headers)
	if rr.Code != http.StatusOK {
		t.Fatalf("download file %d = %d %s", fileID, rr.Code, rr.Body.String())
	}
	return rr.Body.Bytes()
}

func parseCSV(t *testing.T, data []byte) [][]string {
	t.Helper()
	rows, err := csv.NewReader(bytes.NewReader(data)).ReadAll()
	if err != nil {
		t.Fatalf("parsing CSV: %v\n%s", err, data)
	}
	return rows
}

func postFormPublicWithIP(t *testing.T, srv *httpapi.Server, path string, body map[string]any, ip string) *httptest.ResponseRecorder {
	t.Helper()
	raw, _ := json.Marshal(body)
	req := httptest.NewRequest(http.MethodPost, path, bytes.NewReader(raw))
	req.Header.Set("Content-Type", "application/json")
	req.RemoteAddr = ip + ":1234"
	rr := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rr, req)
	return rr
}

// createFormLink adds one collection link to a form and returns the form as
// the API sees it, so the caller can pick the link out by audience or label.
func createFormLink(t *testing.T, srv *httpapi.Server, formID int64, body map[string]any, headers map[string]string) map[string]any {
	t.Helper()
	code, form := do(t, srv, http.MethodPost, fmt.Sprintf("/api/v1/forms/%d/links", formID), body, headers)
	if code != http.StatusOK {
		t.Fatalf("creating link = %d %v", code, form)
	}
	return form
}

func linkByName(t *testing.T, form map[string]any, label string) map[string]any {
	t.Helper()
	links, _ := form["links"].([]any)
	for _, raw := range links {
		l, _ := raw.(map[string]any)
		if str(l, "label") == label {
			return l
		}
	}
	t.Fatalf("link %q not found in %v", label, form["links"])
	return nil
}

func TestFormsLifecycleSharingFieldsAndLinks(t *testing.T) {
	db := testMigratedDB(t)
	srv := newServer(t, db)
	_, admin := seedAdmin(t, srv, db)
	alice := mailUser(t, srv, db, "alice@example.com")
	bob := mailUser(t, srv, db, "bob@example.com")
	carol := mailUser(t, srv, db, "carol@example.com")

	// One organization with a group Bob belongs to, so group sharing can be
	// exercised through the real endpoints.
	code, wg := do(t, srv, http.MethodPost, "/api/v1/admin/workgroups",
		map[string]any{"name": "Forms Org", "domain": "example.com"}, admin)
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

	// Alice's drive root holds the links' target files.
	code, home := do(t, srv, http.MethodGet, "/api/v1/files/", nil, alice)
	if code != http.StatusOK {
		t.Fatalf("drive home = %d %v", code, home)
	}
	rootID := num(home["folder"].(map[string]any), "id")

	// A form on its own carries no output file: links do.
	code, created := do(t, srv, http.MethodPost, "/api/v1/forms", map[string]any{
		"title":       "Registration",
		"description": "<p>Tell us about <strong>you</strong>.</p>",
		"fields": []map[string]any{
			{"name": "Full name", "type": "short_text", "required": true},
			{"name": "Email", "type": "email", "required": false},
			{"name": "Score", "type": "number", "settings": map[string]any{"min": 0, "max": 10}},
			{"name": "Interests", "type": "checkboxes", "options": []string{"News", "Events"}},
			{"name": "Agree", "type": "checkbox", "required": true},
			{"name": "Rating", "type": "rating"},
		},
	}, alice)
	if code != http.StatusCreated {
		t.Fatalf("creating form = %d %v", code, created)
	}
	formID := num(created, "id")
	if links, _ := created["links"].([]any); len(links) != 0 {
		t.Errorf("new form already has links: %v", created["links"])
	}
	fieldID := func(name string) string {
		return fmt.Sprint(num(formFieldByName(t, created, name), "id"))
	}

	// Creating a link creates its target file with headers immediately.
	created = createFormLink(t, srv, formID, map[string]any{
		"label": "Public run", "audience": "anyone",
		"targetFolderId": rootID, "targetName": "registrations", "format": "csv",
	}, alice)
	publicLink := linkByName(t, created, "Public run")
	token := str(publicLink, "token")
	outputFileID := num(publicLink, "targetFileId")
	if formID == 0 || token == "" || outputFileID == 0 {
		t.Fatalf("created link lacks id/token/target file: %v", publicLink)
	}
	if !strings.HasSuffix(str(publicLink, "url"), "/forms/"+token) {
		t.Errorf("link url = %q", str(publicLink, "url"))
	}
	rows := parseCSV(t, downloadFile(t, srv, outputFileID, alice))
	if rows[0][0] != "Submitted at" || rows[0][3] != "Full name" || rows[0][8] != "Rating" {
		t.Fatalf("initial CSV headers = %v", rows[0])
	}
	if len(rows) != 1 {
		t.Fatalf("new link output should have only a header row, got %d rows", len(rows))
	}

	// Share with Bob (fill) and Carol (fill, then edit).
	code, _ = do(t, srv, http.MethodPost, fmt.Sprintf("/api/v1/forms/%d/shares", formID), map[string]any{
		"subjectKind": "user", "address": "bob@example.com", "level": "fill",
	}, alice)
	if code != http.StatusOK {
		t.Fatalf("sharing with bob = %d", code)
	}
	code, _ = do(t, srv, http.MethodPost, fmt.Sprintf("/api/v1/forms/%d/shares", formID), map[string]any{
		"subjectKind": "user", "address": "carol@example.com", "level": "fill",
	}, alice)
	if code != http.StatusOK {
		t.Fatalf("sharing with carol = %d", code)
	}
	code, bobForm := do(t, srv, http.MethodGet, fmt.Sprintf("/api/v1/forms/%d", formID), nil, bob)
	if code != http.StatusOK || str(bobForm, "accessLevel") != "fill" {
		t.Fatalf("bob form view = %d %v", code, bobForm)
	}
	if _, leaked := bobForm["shares"]; leaked {
		t.Errorf("a fill recipient sees the share list: %v", bobForm)
	}
	if _, leaked := bobForm["links"]; leaked {
		t.Errorf("a fill recipient sees the links: %v", bobForm)
	}

	// An internal link answers only signed-in users: anonymous visitors get
	// 403 and the fill page can offer a sign-in instead of the form.
	created = createFormLink(t, srv, formID, map[string]any{
		"label": "Staff run", "audience": "internal",
		"targetFolderId": rootID, "targetName": "staff", "format": "csv",
	}, alice)
	internalLink := linkByName(t, created, "Staff run")
	internalToken := str(internalLink, "token")
	internalFileID := num(internalLink, "targetFileId")
	code, _ = do(t, srv, http.MethodGet, "/api/v1/forms/public/"+internalToken, nil, nil)
	if code != http.StatusForbidden {
		t.Errorf("anonymous internal link = %d, want 403", code)
	}
	code, _ = do(t, srv, http.MethodPost, fmt.Sprintf("/api/v1/forms/links/%s/submit", internalToken),
		map[string]any{"answers": map[string]any{}}, nil)
	if code != http.StatusUnauthorized {
		t.Errorf("anonymous internal submit = %d, want 401", code)
	}
	code, _ = do(t, srv, http.MethodGet, fmt.Sprintf("/api/v1/forms/links/%s", internalToken), nil, nil)
	if code != http.StatusUnauthorized {
		t.Errorf("anonymous internal link view = %d, want 401", code)
	}

	// Required field validation and then a valid authenticated submission
	// through the internal link.
	code, _ = do(t, srv, http.MethodPost, fmt.Sprintf("/api/v1/forms/links/%s/submit", internalToken),
		map[string]any{"answers": map[string]any{fieldID("Full name"): "Bob"}}, bob)
	if code != http.StatusBadRequest {
		t.Errorf("missing required checkbox = %d, want 400", code)
	}
	code, _ = do(t, srv, http.MethodPost, fmt.Sprintf("/api/v1/forms/links/%s/submit", internalToken),
		map[string]any{"answers": map[string]any{
			fieldID("Full name"): "Bob",
			fieldID("Email"):     "bob@example.com",
			fieldID("Score"):     7,
			fieldID("Interests"): []string{"News", "Events"},
			fieldID("Agree"):     true,
			fieldID("Rating"):    4,
		}}, bob)
	if code != http.StatusCreated {
		t.Fatalf("bob internal submit = %d", code)
	}
	// The default limit is one submission per signed-in user per link.
	code, _ = do(t, srv, http.MethodPost, fmt.Sprintf("/api/v1/forms/links/%s/submit", internalToken),
		map[string]any{"answers": map[string]any{
			fieldID("Full name"): "Bob Again", fieldID("Agree"): true,
		}}, bob)
	if code != http.StatusTooManyRequests {
		t.Errorf("bob second submit on the same link = %d, want 429", code)
	}
	// The other link is a separate run: Bob can answer it once as well.
	code, _ = do(t, srv, http.MethodPost, fmt.Sprintf("/api/v1/forms/links/%s/submit", internalToken),
		map[string]any{"answers": map[string]any{}}, carol)
	if code != http.StatusBadRequest {
		t.Errorf("carol incomplete submit = %d, want 400 (missing required)", code)
	}
	rows = parseCSV(t, downloadFile(t, srv, internalFileID, alice))
	if len(rows) != 2 || rows[1][3] != "Bob" || rows[1][4] != "bob@example.com" || rows[1][6] != "News, Events" || rows[1][7] != "Yes" || rows[1][8] != "4" {
		t.Fatalf("internal CSV after bob = %v", rows)
	}
	// The public link's file only holds responses collected through it.
	rows = parseCSV(t, downloadFile(t, srv, outputFileID, alice))
	if len(rows) != 1 {
		t.Errorf("public CSV should still hold only headers, got %v", rows)
	}

	// Fill permission cannot edit; edit permission can.
	code, _ = do(t, srv, http.MethodPut, fmt.Sprintf("/api/v1/forms/%d", formID), map[string]any{
		"title": "Blocked", "description": "", "fields": []map[string]any{
			{"id": num(formFieldByName(t, created, "Full name"), "id"), "name": "Full name", "type": "short_text", "required": true},
		},
	}, carol)
	if code != http.StatusForbidden {
		t.Errorf("fill user editing = %d, want 403", code)
	}
	code, _ = do(t, srv, http.MethodPost, fmt.Sprintf("/api/v1/forms/%d/shares", formID), map[string]any{
		"subjectKind": "user", "address": "carol@example.com", "level": "edit",
	}, alice)
	if code != http.StatusOK {
		t.Fatalf("upgrading carol = %d", code)
	}

	// Adding a field appends a column in every link's file; deleting one keeps
	// its old column and the existing row's value.
	fullNameID := num(formFieldByName(t, created, "Full name"), "id")
	scoreID := num(formFieldByName(t, created, "Score"), "id")
	interestsID := num(formFieldByName(t, created, "Interests"), "id")
	agreeID := num(formFieldByName(t, created, "Agree"), "id")
	ratingID := num(formFieldByName(t, created, "Rating"), "id")
	code, updated := do(t, srv, http.MethodPut, fmt.Sprintf("/api/v1/forms/%d", formID), map[string]any{
		"title": "Registration updated", "description": "<p>Updated</p>",
		"fields": []map[string]any{
			{"id": fullNameID, "name": "Full name", "type": "short_text", "required": true},
			{"id": scoreID, "name": "Score", "type": "number", "settings": map[string]any{"min": 0, "max": 10}},
			{"id": interestsID, "name": "Interests", "type": "checkboxes", "options": []string{"News", "Events"}},
			{"id": agreeID, "name": "Agree", "type": "checkbox", "required": true},
			{"id": ratingID, "name": "Rating", "type": "rating"},
			{"name": "New field", "type": "long_text", "required": false},
		},
	}, carol)
	if code != http.StatusOK {
		t.Fatalf("carol updating form = %d %v", code, updated)
	}
	if str(updated, "title") != "Registration updated" {
		t.Errorf("title = %q", str(updated, "title"))
	}
	newFieldID := num(formFieldByName(t, updated, "New field"), "id")
	if newFieldID <= ratingID {
		t.Errorf("new field id = %d, want appended after %d", newFieldID, ratingID)
	}
	rows = parseCSV(t, downloadFile(t, srv, internalFileID, alice))
	wantHeaders := []string{"Submitted at", "Submitted by", "IP address", "Full name", "Email", "Score", "Interests", "Agree", "Rating", "New field"}
	if len(rows[0]) != len(wantHeaders) {
		t.Fatalf("headers after field changes = %v, want %v", rows[0], wantHeaders)
	}
	for i, want := range wantHeaders {
		if rows[0][i] != want {
			t.Errorf("header %d = %q, want %q (all: %v)", i, rows[0][i], want, rows[0])
		}
	}
	if rows[1][4] != "bob@example.com" {
		t.Errorf("old deleted field's value was lost: %v", rows[1])
	}
	if rows[1][9] != "" {
		t.Errorf("new column in old row = %q, want empty", rows[1][9])
	}

	// Share with the organization group as manager: Bob is a member and can
	// read submissions; Carol is not and cannot.
	code, _ = do(t, srv, http.MethodPost, fmt.Sprintf("/api/v1/forms/%d/shares", formID), map[string]any{
		"subjectKind": "group", "groupId": groupID, "level": "manage",
	}, alice)
	if code != http.StatusOK {
		t.Fatalf("sharing with group = %d", code)
	}
	code, subs := do(t, srv, http.MethodGet, fmt.Sprintf("/api/v1/forms/%d/submissions", formID), nil, bob)
	if code != http.StatusOK || len(subs["submissions"].([]any)) != 1 {
		t.Fatalf("group manager reading submissions = %d %v", code, subs)
	}
	code, _ = do(t, srv, http.MethodGet, fmt.Sprintf("/api/v1/forms/%d/submissions", formID), nil, carol)
	if code != http.StatusForbidden {
		t.Errorf("non-manager reading submissions = %d, want 403", code)
	}

	// Public link: no auth, captcha required, configurable per-IP limit.
	code, pub := do(t, srv, http.MethodGet, "/api/v1/forms/public/"+token, nil, nil)
	if code != http.StatusOK || str(pub, "title") != "Registration updated" {
		t.Fatalf("public form = %d %v", code, pub)
	}
	if _, leaked := pub["publicToken"]; leaked {
		t.Errorf("public form leaks publicToken: %v", pub)
	}
	if _, leaked := pub["owner"]; leaked {
		t.Errorf("public form leaks owner: %v", pub)
	}
	if captchaRequired, _ := pub["captchaRequired"].(bool); !captchaRequired {
		t.Errorf("public form does not advertise captcha: %v", pub)
	}
	if str(pub, "audience") != "anyone" {
		t.Errorf("public form audience = %q", str(pub, "audience"))
	}
	answers := map[string]any{
		fieldID("Full name"):   "External",
		fieldID("Agree"):       true,
		fmt.Sprint(newFieldID): "hello",
	}
	code, _ = do(t, srv, http.MethodPost, "/api/v1/forms/public/"+token+"/submit",
		map[string]any{"answers": answers, "captcha_token": "bad", "captcha_answer": "BAD"}, nil)
	if code != http.StatusBadRequest {
		t.Errorf("public submit without captcha = %d, want 400", code)
	}
	pm := testCaptcha(t)
	issue := func() (string, string) {
		ch, err := pm.Issue()
		if err != nil {
			t.Fatal(err)
		}
		return ch.Token, solveCaptcha(t, captcha.Challenge{Token: ch.Token})
	}
	ct, ca := issue()
	rr := postFormPublicWithIP(t, srv, "/api/v1/forms/public/"+token+"/submit",
		map[string]any{"answers": answers, "captcha_token": ct, "captcha_answer": ca}, "203.0.113.10")
	if rr.Code != http.StatusCreated {
		t.Fatalf("public submit with captcha = %d %s", rr.Code, rr.Body.String())
	}
	// Same IP reached the default limit of one per IP.
	ct, ca = issue()
	rr = postFormPublicWithIP(t, srv, "/api/v1/forms/public/"+token+"/submit",
		map[string]any{"answers": answers, "captcha_token": ct, "captcha_answer": ca}, "203.0.113.10")
	if rr.Code != http.StatusTooManyRequests {
		t.Errorf("second public submit from same IP = %d, want 429", rr.Code)
	}
	// Another IP can still submit.
	ct, ca = issue()
	rr = postFormPublicWithIP(t, srv, "/api/v1/forms/public/"+token+"/submit",
		map[string]any{"answers": map[string]any{
			fieldID("Full name"): "External 2", fieldID("Agree"): true,
		}, "captcha_token": ct, "captcha_answer": ca}, "203.0.113.11")
	if rr.Code != http.StatusCreated {
		t.Errorf("public submit from another IP = %d %s", rr.Code, rr.Body.String())
	}
	rows = parseCSV(t, downloadFile(t, srv, outputFileID, alice))
	if len(rows) != 3 || rows[1][3] != "External" || rows[1][9] != "hello" || rows[2][3] != "External 2" {
		t.Fatalf("public CSV after submissions = %v", rows)
	}

	// XLSX output is a real workbook archive and keeps the same columns/rows.
	code, xlsxForm := do(t, srv, http.MethodPost, "/api/v1/forms", map[string]any{
		"title":  "Workbook",
		"fields": []map[string]any{{"name": "Name", "type": "short_text", "required": true}},
	}, alice)
	if code != http.StatusCreated {
		t.Fatalf("creating xlsx form = %d %v", code, xlsxForm)
	}
	xlsxForm = createFormLink(t, srv, num(xlsxForm, "id"), map[string]any{
		"label": "Workbook run", "audience": "anyone",
		"targetFolderId": rootID, "targetName": "workbook", "format": "xlsx",
	}, alice)
	xlsxFileID := num(linkByName(t, xlsxForm, "Workbook run"), "targetFileId")
	xlsxData := downloadFile(t, srv, xlsxFileID, alice)
	zr, err := zip.NewReader(bytes.NewReader(xlsxData), int64(len(xlsxData)))
	if err != nil {
		t.Fatalf("xlsx is not a zip: %v", err)
	}
	var sheet string
	for _, f := range zr.File {
		if f.Name == "xl/worksheets/sheet1.xml" {
			rc, _ := f.Open()
			b, _ := io.ReadAll(rc)
			rc.Close()
			sheet = string(b)
		}
	}
	if !strings.Contains(sheet, "Submitted at") || !strings.Contains(sheet, "Name") {
		t.Errorf("xlsx sheet missing headers: %s", sheet)
	}

	// Deleting a link closes its URL; the responses and the target file stay.
	code, afterDelete := do(t, srv, http.MethodDelete,
		fmt.Sprintf("/api/v1/forms/%d/links/%d", formID, num(internalLink, "id")), nil, alice)
	if code != http.StatusOK {
		t.Fatalf("deleting link = %d %v", code, afterDelete)
	}
	if links, _ := afterDelete["links"].([]any); len(links) != 1 {
		t.Errorf("links after delete = %v", afterDelete["links"])
	}
	code, _ = do(t, srv, http.MethodPost, fmt.Sprintf("/api/v1/forms/links/%s/submit", internalToken),
		map[string]any{"answers": map[string]any{}}, bob)
	if code != http.StatusNotFound {
		t.Errorf("submit through a deleted link = %d, want 404", code)
	}
	rows = parseCSV(t, downloadFile(t, srv, internalFileID, alice))
	if len(rows) != 2 {
		t.Errorf("deleted link target file should keep its rows, got %v", rows)
	}

	// Uninvited users cannot open the private form.
	code, _ = do(t, srv, http.MethodGet, fmt.Sprintf("/api/v1/forms/%d", formID), nil, nil)
	if code != http.StatusUnauthorized {
		t.Errorf("anonymous private form = %d, want 401", code)
	}
}

func TestFormsSectionsAndConditionalFields(t *testing.T) {
	db := testMigratedDB(t)
	srv := newServer(t, db)
	seedAdmin(t, srv, db)
	alice := mailUser(t, srv, db, "alice@example.com")
	bob := mailUser(t, srv, db, "bob@example.com")

	code, home := do(t, srv, http.MethodGet, "/api/v1/files/", nil, alice)
	if code != http.StatusOK {
		t.Fatalf("drive home = %d %v", code, home)
	}
	rootID := num(home["folder"].(map[string]any), "id")

	// New fields use negative temporary ids from the builder, and conditions
	// point at those temporary ids; the server must remap them to the stored
	// field ids.
	fields := []map[string]any{
		{"id": -1, "name": "Details", "type": "section"},
		{"id": -2, "name": "Has company", "type": "checkbox"},
		{"id": -3, "name": "Company name", "type": "short_text", "required": true,
			"condition": map[string]any{"fieldId": -2, "operator": "checked"}},
		{"id": -4, "name": "Contact method", "type": "radio", "options": []string{"Email", "Phone"}},
		{"id": -5, "name": "Phone number", "type": "short_text", "required": true,
			"condition": map[string]any{"fieldId": -4, "operator": "equals", "value": "Phone"}},
		{"id": -6, "name": "Topics", "type": "checkboxes", "options": []string{"Billing", "Support"}},
		{"id": -7, "name": "Billing note", "type": "short_text",
			"condition": map[string]any{"fieldId": -6, "operator": "includes", "value": "Billing"}},
	}
	code, created := do(t, srv, http.MethodPost, "/api/v1/forms", map[string]any{
		"title": "Conditional", "limitOnePerUser": false, "ipLimit": 0, "fields": fields,
	}, alice)
	if code != http.StatusCreated {
		t.Fatalf("creating form = %d %v", code, created)
	}
	formID := num(created, "id")
	created = createFormLink(t, srv, formID, map[string]any{
		"label": "Run", "audience": "internal",
		"targetFolderId": rootID, "targetName": "conditional", "format": "csv",
	}, alice)
	link := linkByName(t, created, "Run")
	linkToken := str(link, "token")
	outputFileID := num(link, "targetFileId")
	code, _ = do(t, srv, http.MethodPost, fmt.Sprintf("/api/v1/forms/%d/shares", formID), map[string]any{
		"subjectKind": "user", "address": "bob@example.com", "level": "fill",
	}, alice)
	if code != http.StatusOK {
		t.Fatalf("sharing form with bob = %d", code)
	}
	submit := func(answers map[string]any, headers map[string]string) int {
		code, body := do(t, srv, http.MethodPost, fmt.Sprintf("/api/v1/forms/links/%s/submit", linkToken),
			map[string]any{"answers": answers}, headers)
		if code == http.StatusCreated {
			return code
		}
		t.Fatalf("submit = %d %v", code, body)
		return code
	}

	section := formFieldByName(t, created, "Details")
	if str(section, "type") != "section" || section["required"] == true {
		t.Errorf("section field = %v", section)
	}
	hasCompanyID := num(formFieldByName(t, created, "Has company"), "id")
	companyField := formFieldByName(t, created, "Company name")
	companyCond, _ := companyField["condition"].(map[string]any)
	if companyCond == nil || num(companyCond, "fieldId") != hasCompanyID {
		t.Errorf("company condition did not remap to stored field %d: %v", hasCompanyID, companyField)
	}
	contactID := num(formFieldByName(t, created, "Contact method"), "id")
	topicsID := num(formFieldByName(t, created, "Topics"), "id")

	// Section headers are not output columns.
	rows := parseCSV(t, downloadFile(t, srv, outputFileID, alice))
	for _, header := range rows[0] {
		if header == "Details" {
			t.Fatalf("section leaked into CSV headers: %v", rows[0])
		}
	}
	if len(rows[0]) != 9 {
		t.Fatalf("CSV headers = %v, want 9 columns without the section", rows[0])
	}

	// Hidden required fields are skipped when their condition is false.
	submit(map[string]any{
		fmt.Sprint(contactID): "Email",
		fmt.Sprint(topicsID):  []string{"Support"},
	}, bob)
	// Checking the box makes the required Company name mandatory.
	code, _ = do(t, srv, http.MethodPost, fmt.Sprintf("/api/v1/forms/links/%s/submit", linkToken), map[string]any{
		"answers": map[string]any{
			fmt.Sprint(hasCompanyID): true,
			fmt.Sprint(contactID):    "Email",
		},
	}, bob)
	if code != http.StatusBadRequest {
		t.Errorf("missing conditionally required field = %d, want 400", code)
	}
	companyID := num(formFieldByName(t, created, "Company name"), "id")
	phoneID := num(formFieldByName(t, created, "Phone number"), "id")
	billingNoteID := num(formFieldByName(t, created, "Billing note"), "id")
	// Choosing Phone shows and requires the phone number.
	code, _ = do(t, srv, http.MethodPost, fmt.Sprintf("/api/v1/forms/links/%s/submit", linkToken), map[string]any{
		"answers": map[string]any{
			fmt.Sprint(hasCompanyID): true,
			fmt.Sprint(companyID):    "Acme",
			fmt.Sprint(contactID):    "Phone",
		},
	}, bob)
	if code != http.StatusBadRequest {
		t.Errorf("missing required phone = %d, want 400", code)
	}
	submit(map[string]any{
		fmt.Sprint(hasCompanyID):  true,
		fmt.Sprint(companyID):     "Acme",
		fmt.Sprint(contactID):     "Phone",
		fmt.Sprint(phoneID):       "+1 555 0100",
		fmt.Sprint(topicsID):      []string{"Billing"},
		fmt.Sprint(billingNoteID): "Net 30",
	}, bob)
	rows = parseCSV(t, downloadFile(t, srv, outputFileID, alice))
	if len(rows) != 3 {
		t.Fatalf("CSV rows after submissions = %d, want 3", len(rows))
	}
	joined := strings.Join(rows[2], "|")
	if !strings.Contains(joined, "Acme") || !strings.Contains(joined, "Net 30") || !strings.Contains(joined, "Phone") {
		t.Errorf("last CSV row = %v", rows[2])
	}

	// Updating with new temporary ids also remaps conditions and clears a
	// condition when the client omits it.
	newFields := []map[string]any{
		{"id": hasCompanyID, "name": "Has company", "type": "checkbox"},
		{"id": companyID, "name": "Company name", "type": "short_text", "required": true},
		{"id": contactID, "name": "Contact method", "type": "radio", "options": []string{"Email", "Phone"}},
		{"id": phoneID, "name": "Phone number", "type": "short_text", "required": true},
		{"id": topicsID, "name": "Topics", "type": "checkboxes", "options": []string{"Billing", "Support"}},
		{"id": billingNoteID, "name": "Billing note", "type": "short_text"},
		{"id": -9, "name": "Needs invoice", "type": "checkbox"},
		{"id": -10, "name": "Invoice email", "type": "email",
			"condition": map[string]any{"fieldId": -9, "operator": "checked"}},
	}
	// A condition that points at a field not on the form is refused.
	code, _ = do(t, srv, http.MethodPut, fmt.Sprintf("/api/v1/forms/%d", formID), map[string]any{
		"title": "Conditional", "description": "",
		"fields": []map[string]any{
			{"id": companyID, "name": "Company name", "type": "short_text",
				"condition": map[string]any{"fieldId": 999999, "operator": "checked"}},
		},
	}, alice)
	if code != http.StatusBadRequest {
		t.Errorf("condition on missing field = %d, want 400", code)
	}
	code, updated := do(t, srv, http.MethodPut, fmt.Sprintf("/api/v1/forms/%d", formID), map[string]any{
		"title": "Conditional", "description": "", "fields": newFields,
	}, alice)
	if code != http.StatusOK {
		t.Fatalf("updating conditional form = %d %v", code, updated)
	}
	if _, has := formFieldByName(t, updated, "Company name")["condition"]; has {
		t.Errorf("removed condition survived update: %v", formFieldByName(t, updated, "Company name"))
	}
	newBoxID := num(formFieldByName(t, updated, "Needs invoice"), "id")
	invoiceEmail := formFieldByName(t, updated, "Invoice email")
	invoiceCond, _ := invoiceEmail["condition"].(map[string]any)
	if invoiceCond == nil || num(invoiceCond, "fieldId") != newBoxID {
		t.Errorf("update condition did not remap to new field %d: %v", newBoxID, invoiceEmail)
	}

	// Conditions must target a checkbox or choice field.
	code, _ = do(t, srv, http.MethodPost, "/api/v1/forms", map[string]any{
		"title": "Bad condition",
		"fields": []map[string]any{
			{"id": -1, "name": "Name", "type": "short_text"},
			{"id": -2, "name": "Other", "type": "short_text",
				"condition": map[string]any{"fieldId": -1, "operator": "checked"}},
		},
	}, alice)
	if code != http.StatusBadRequest {
		t.Errorf("condition on text field = %d, want 400", code)
	}
}
