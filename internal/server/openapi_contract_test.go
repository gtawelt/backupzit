package server_test

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/max-zit/backupzit/internal/server"
)

// Every answer of the REST API that any test of this package gets is
// compared with openapi.json: checkAPIContract sits in front of the console
// in setup, so an undocumented status or error body fails that test.

var contractDoc = sync.OnceValues(func() (openAPIDoc, error) {
	var doc openAPIDoc
	raw, err := os.ReadFile("openapi.json")
	if err == nil {
		err = json.Unmarshal(raw, &doc)
	}
	return doc, err
})

// findOperation is the documented operation of a request, nil for none.
func findOperation(doc openAPIDoc, method, path string) (openAPIOperation, bool) {
	want := strings.Split(path, "/")
	for _, exact := range []bool{true, false} { // /runs before /{id}
		for p, ops := range doc.Paths {
			have := strings.Split(p, "/")
			if len(have) != len(want) {
				continue
			}
			match := true
			for i := range have {
				match = match && (have[i] == want[i] || !exact && have[i] == "{id}")
			}
			if op, ok := ops[strings.ToLower(method)]; match && ok {
				return op, true
			}
		}
	}
	return openAPIOperation{}, false
}

type contractWriter struct {
	http.ResponseWriter
	status int
	body   bytes.Buffer
}

func (w *contractWriter) WriteHeader(code int) {
	if w.status == 0 {
		w.status = code
	}
	w.ResponseWriter.WriteHeader(code)
}

func (w *contractWriter) Write(b []byte) (int, error) {
	if w.status == 0 {
		w.status = http.StatusOK
	}
	w.body.Write(b)
	return w.ResponseWriter.Write(b)
}

func checkAPIContract(t testing.TB, h http.Handler) http.Handler {
	doc, err := contractDoc()
	if err != nil {
		t.Fatal(err)
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		op, ok := findOperation(doc, r.Method, r.URL.Path)
		if !ok || strings.HasSuffix(r.URL.Path, "/openapi.json") {
			h.ServeHTTP(w, r)
			return
		}
		method, path := r.Method, r.URL.Path
		cw := &contractWriter{ResponseWriter: w}
		h.ServeHTTP(cw, r)
		resp, ok := op.Responses[strconv.Itoa(cw.status)]
		if !ok {
			t.Errorf("%s %s answered %d, which openapi.json does not name: %.200s", method, path, cw.status, cw.body.String())
			return
		}
		if cw.status < 400 {
			return // assertAPIResponseMatchesSchema looks at these
		}
		typ, _, _ := strings.Cut(w.Header().Get("Content-Type"), ";")
		content, ok := resp.Content[typ]
		if !ok {
			t.Errorf("%s %s: error %d has the undocumented type %q", method, path, cw.status, typ)
			return
		}
		var v any
		if err := json.Unmarshal(cw.body.Bytes(), &v); err != nil {
			t.Errorf("%s %s: error %d is not JSON: %v", method, path, cw.status, err)
		} else if err := checkSchema(doc, content.Schema, v, "$"); err != nil {
			t.Errorf("%s %s: error %d does not match openapi.json: %v", method, path, cw.status, err)
		}
	})
}

// apiRequest calls the API; accept and body may be empty.
func apiRequest(t *testing.T, e *env, token, method, path, accept, body string) (*http.Response, string) {
	t.Helper()
	req, _ := http.NewRequest(method, e.ts.URL+path, strings.NewReader(body))
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	if accept != "" {
		req.Header.Set("Accept", accept)
	}
	resp, err := e.ts.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp, string(b)
}

// roleTokens are API tokens of one user per role, by the role's name in
// openapi.json.
func roleTokens(t *testing.T, e *env) map[string]string {
	t.Helper()
	out := map[string]string{}
	for name, role := range apiRoles {
		id, err := e.store.CreateUser(e.ctx, server.User{Username: "u-" + role, Role: role}, "role-pass-12345")
		if err != nil {
			t.Fatal(err)
		}
		u, err := e.store.GetUser(e.ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		if out[name], err = e.store.CreateAPIToken(e.ctx, u, role, role, 30); err != nil {
			t.Fatal(err)
		}
	}
	return out
}

var apiRoles = map[string]string{"viewer": "viewer", "restore operator": "restore", "operator": "operator", "administrator": "admin"}
var apiRoleOrder = []string{"viewer", "restore operator", "operator", "administrator"}

// TestOpenAPIErrorsHappen provokes the errors every operation documents and
// checks that the documented role is the one that is needed. The bodies are
// compared by checkAPIContract, in both forms.
func TestOpenAPIErrorsHappen(t *testing.T) {
	e := setup(t)
	doc, _ := contractDoc()
	tokens := roleTokens(t, e)
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := e.pool.Exec(e.ctx, sql, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec(`UPDATE api_tokens SET may_create_jobs=true WHERE role='admin'`)

	type operation struct {
		method, path, role string
		doc                openAPIOperation
	}
	var ops []operation
	var open []string
	role := regexp.MustCompile(`^Role: ([a-z ]+)`)
	for p, byMethod := range doc.Paths {
		for m, op := range byMethod {
			if op.OperationID == "getOpenAPI" {
				continue
			}
			if op.open() { // no role and no token: nothing below applies
				open = append(open, op.OperationID)
				continue
			}
			x := operation{strings.ToUpper(m), p, "viewer", op}
			if g := role.FindStringSubmatch(op.Description); g != nil {
				x.role = g[1]
			} else if op.OperationID != "getZitInfo" {
				t.Errorf("%s %s does not name its role", x.method, p)
			}
			ops = append(ops, x)
			for _, code := range []string{"401", "403", "429", "500"} {
				if _, ok := op.Responses[code]; !ok {
					t.Errorf("%s %s does not document %s", x.method, p, code)
				}
			}
		}
	}
	// expect calls an operation in both error forms.
	expect := func(x operation, token, path string, want int) {
		t.Helper()
		for _, accept := range []string{"", "application/problem+json"} {
			resp, body := apiRequest(t, e, token, x.method, path, accept, "{}")
			if resp.StatusCode != want {
				t.Errorf("%s %s (Accept %q) = %d, want %d: %.200s", x.method, path, accept, resp.StatusCode, want, body)
			}
			if typ := resp.Header.Get("Content-Type"); accept != "" && typ != accept {
				t.Errorf("%s %s: asked for %s, got %q", x.method, path, accept, typ)
			}
		}
	}
	slices.Sort(open)
	if want := []string{"exchangeConnectCode", "getConnect"}; !slices.Equal(open, want) {
		t.Errorf("operations without a token: %q, want %q", open, want)
	}
	// These need the right of a FullZit connection, whatever the role.
	c := newClient(t, e)
	c.login("admin", "admin-pass-123")
	files := *fzExchange(t, e, fzAllow(t, c, url.Values{"restore_files": {"on"}, "restore_free": {"on"}})).ActionToken
	// Refused codes; the eleventh of a minute waits (a FullZit asks without
	// a token, so there is no failed sign-in to count).
	exchange := operation{method: "POST", path: "/api/v1/connect/token"}
	for range 5 {
		expect(exchange, "", exchange.path, 400)
	}
	expect(exchange, "", exchange.path, 429)
	_, job := historyRuns(t, e, 1)
	admin := tokens["administrator"]
	ofConnection := []string{"listRunFiles", "findRunFiles", "restoreRunFiles", "getApproval"}
	full := func(x operation) string {
		if slices.Contains(ofConnection, x.doc.OperationID) {
			return files
		}
		return admin
	}
	for _, x := range ops {
		missing := strings.ReplaceAll(x.path, "{id}", "999999")
		at := slices.Index(apiRoleOrder, x.role)
		if at < 0 {
			t.Fatalf("%s %s: unknown role %q", x.method, x.path, x.role)
		}
		if at > 0 {
			expect(x, tokens[apiRoleOrder[at-1]], missing, 403)
		}
		if id := x.doc.OperationID; slices.Contains(ofConnection[:3], id) {
			expect(x, admin, missing, 403)
		} else if id != "createJob" && id != "endConnection" { // need more than their role
			if resp, body := apiRequest(t, e, tokens[x.role], x.method, missing, "", "{}"); resp.StatusCode == 403 {
				t.Errorf("%s %s refuses its documented role %q: %s", x.method, missing, x.role, body)
			}
		}
		if strings.Contains(x.path, "{id}") {
			expect(x, full(x), strings.ReplaceAll(x.path, "{id}", "x"), 400)
			if x.doc.OperationID == "restoreFiles" { // reads the body first
				resp, body := apiRequest(t, e, admin, x.method, missing, "", `{"target":"D:/x"}`)
				if resp.StatusCode != 404 {
					t.Errorf("restore of a missing run = %d %s", resp.StatusCode, body)
				}
			} else {
				expect(x, full(x), missing, 404)
			}
		}
		for _, p := range x.doc.Parameters {
			if p.In != "query" || p.typ() == "string" && p.Schema["format"] != "date" {
				continue
			}
			// These two always ignored a job or agent that is no number.
			if id := x.doc.OperationID; id != "getReport" && (id != "listRuns" || p.Name == "limit") {
				expect(x, full(x), strings.ReplaceAll(x.path, "{id}", strconv.FormatInt(job, 10))+"?"+p.Name+"=x", 400)
			}
		}
		if x.doc.OperationID == "createJob" {
			expect(x, admin, missing, 400)
		}
		resp, _ := apiRequest(t, e, "bzt_wrong", x.method, missing, "", "{}")
		if resp.StatusCode != 401 {
			t.Errorf("%s %s with a wrong token = %d", x.method, missing, resp.StatusCode)
		}
		exec(`DELETE FROM login_blocks`)
	}

	// Blocked address, then a required second factor, then a broken database.
	exec(`INSERT INTO login_blocks(ip, until, reason) VALUES('127.0.0.1', now()+interval '1 hour', 'test')`)
	for _, x := range ops {
		expect(x, admin, strings.ReplaceAll(x.path, "{id}", "999999"), 429)
	}
	exec(`DELETE FROM login_blocks`)
	for _, table := range []string{"jobs", "runs", "agents", "storage_targets", "approvals", "audit_log", "job_templates"} {
		exec(`ALTER TABLE ` + table + ` RENAME TO gone_` + table)
	}
	for _, x := range ops {
		body := "{}"
		switch x.doc.OperationID {
		case "getZitInfo":
			continue // reads none of these tables
		case "endConnection":
			continue // refuses a token without a connection before it reads
		case "createJob":
			body = `{"template_id":1,"agent_id":1,"name":"a"}`
		case "restoreFiles":
			body = `{"target":"D:/x"}`
		}
		if resp, b := apiRequest(t, e, full(x), x.method, strings.ReplaceAll(x.path, "{id}", "1"), "", body); resp.StatusCode != 500 || strings.Contains(b, "relation") {
			t.Errorf("%s %s with a broken database = %d %s", x.method, x.path, resp.StatusCode, b)
		}
	}
}

// historyRuns makes an agent with a job, a second job, and n backups per
// job; pairs of them were queued in the same instant.
func historyRuns(t *testing.T, e *env, n int) (agentID, jobID int64) {
	t.Helper()
	agentID = enrollTestAgent(t, e, "pc1")
	var target int64
	if err := e.pool.QueryRow(e.ctx, `INSERT INTO storage_targets(name, kind, url) VALUES('nas', 'local', 'file:///b') RETURNING id`).Scan(&target); err != nil {
		t.Fatal(err)
	}
	at := time.Now().Add(-time.Hour)
	for _, name := range []string{"other", "docs"} {
		if err := e.pool.QueryRow(e.ctx, `INSERT INTO jobs(agent_id, target_id, name, paths, schedule, enabled, kind)
			VALUES($1, $2, $3, '{/d}', '0 3 * * *', true, 'files') RETURNING id`, agentID, target, name).Scan(&jobID); err != nil {
			t.Fatal(err)
		}
		for i := range n {
			if _, err := e.pool.Exec(e.ctx, `INSERT INTO runs(agent_id, job_id, kind, status, repo_url, target_id, snapshot_id, queued_at, finished_at, stats)
				VALUES($1, $2, 'backup', 'success', 'file:///b', $3, 'snap', $4, $4, '{"bytes": 5}')`, agentID, jobID, target, at.Add(-time.Duration(i/2)*time.Minute)); err != nil {
				t.Fatal(err)
			}
		}
	}
	return agentID, jobID
}

// TestAPIPaging follows the Link header through each list and must see every
// entry once, also when entries share their time and new ones arrive.
func TestAPIPaging(t *testing.T) {
	e := setup(t)
	_, job := historyRuns(t, e, 7)
	tok := roleTokens(t, e)["administrator"]
	for i := range 5 {
		if _, err := e.store.AppendAudit(e.ctx, "pat", "job.edit", strconv.Itoa(i), "10.0.0.1"); err != nil {
			t.Fatal(err)
		}
	}
	jobQ := "job=" + strconv.FormatInt(job, 10)
	for _, c := range []struct {
		path, query, id string
		want            int
	}{
		{"/api/v1/runs", "", "id", 14}, {"/api/v1/runs", jobQ, "id", 7},
		{"/api/v1/restore-points", "", "run_id", 14}, {"/api/v1/restore-points", jobQ, "run_id", 7},
		{"/api/v1/audit", "user=pat&action=job.edit", "id", 5},
	} {
		if _, err := e.pool.Exec(e.ctx, `UPDATE audit_log SET username='new' WHERE detail='new'`); err != nil {
			t.Fatal(err)
		}
		ids := func(body string) (out []float64) {
			var list []map[string]any
			if err := json.Unmarshal([]byte(body), &list); err != nil {
				t.Fatalf("%s: %v %s", c.path, err, body)
			}
			for _, x := range list {
				out = append(out, x[c.id].(float64))
			}
			return out
		}
		resp, body := apiRequest(t, e, tok, "GET", c.path+"?"+c.query, "", "")
		all := ids(body)
		if len(all) != c.want || resp.Header.Get("Link") != "" {
			t.Fatalf("%s?%s: %d entries, want %d; Link %q", c.path, c.query, len(all), c.want, resp.Header.Get("Link"))
		}
		var got []float64
		next := c.path + "?limit=3&" + c.query
		for pages := 0; next != ""; pages++ {
			if pages > 10 {
				t.Fatal("paging does not end")
			}
			resp, body := apiRequest(t, e, tok, "GET", next, "", "")
			got = append(got, ids(body)...)
			link := resp.Header.Get("Link")
			next = strings.TrimSuffix(strings.TrimPrefix(link, "<"), `>; rel="next"`)
			if u, err := url.Parse(next); err != nil || link != "" && u.Query().Get("cursor") == "" {
				t.Fatalf("Link %q", link)
			}
			// Something new on top must not move the pages.
			if _, err := e.store.AppendAudit(e.ctx, "pat", "job.edit", "new", ""); err != nil {
				t.Fatal(err)
			}
			if _, err := e.pool.Exec(e.ctx, `INSERT INTO runs(agent_id, job_id, kind, status, repo_url, target_id, snapshot_id) SELECT agent_id, id, 'backup', 'success', 'x', target_id, 'new' FROM jobs`); err != nil {
				t.Fatal(err)
			}
		}
		if !slices.Equal(got, all) {
			t.Errorf("%s?%s by pages: %v, at once: %v", c.path, c.query, got, all)
		}
		if _, err := e.pool.Exec(e.ctx, `DELETE FROM runs WHERE snapshot_id='new'`); err != nil {
			t.Fatal(err)
		}
	}
	// PostgreSQL stores no NUL: a bad request, not an internal error.
	if resp, body := apiRequest(t, e, tok, "GET", "/api/v1/audit?user=%00", "", ""); resp.StatusCode != 400 {
		t.Errorf("user with NUL = %d %s", resp.StatusCode, body)
	}
	for _, bad := range []string{"x", "MS4x!", "LTEuMQ", "OTk5OTk5OTk5OTk5OTk5OTk5OS4x"} {
		if resp, _ := apiRequest(t, e, tok, "GET", "/api/v1/runs?cursor="+bad, "", ""); resp.StatusCode != 400 {
			t.Errorf("cursor %q = %d, want 400", bad, resp.StatusCode)
		}
	}
}

// TestAPIReadsLikeThePages: the read endpoints answer what their pages show,
// match openapi.json, and need the same role as the page.
func TestAPIReadsLikeThePages(t *testing.T) {
	e := setup(t)
	historyRuns(t, e, 2)
	tokens := roleTokens(t, e)
	if _, err := e.pool.Exec(e.ctx, `INSERT INTO approvals(action, object_id, object_name, requested_by, payload) VALUES('agent.delete', 77, 'old-laptop', 'pat', '{"secret":"hidden-value"}')`); err != nil {
		t.Fatal(err)
	}
	if _, err := e.store.AppendAudit(e.ctx, "pat", "job.edit", "changed the docs job", "10.0.0.1"); err != nil {
		t.Fatal(err)
	}
	endpoints := []struct{ api, page, both string }{
		{"/api/v1/restore-points", "/restore?type=files", "docs"},
		{"/api/v1/audit", "/audit", "changed the docs job"},
		{"/api/v1/approvals", "/approvals", "old-laptop"},
		{"/api/v1/calendar", "/calendar", "docs"},
		{"/api/v1/recovery-readiness", "/recovery", "pc1"},
	}
	for name, role := range apiRoles {
		c := newClient(t, e)
		if !c.login("u-"+role, "role-pass-12345") {
			t.Fatalf("login as %s", role)
		}
		for _, x := range endpoints {
			page, _, html := c.do("GET", x.page, nil)
			resp, body := apiRequest(t, e, tokens[name], "GET", x.api, "", "")
			if (page == 200) != (resp.StatusCode == 200) {
				t.Errorf("%s: %s = %d but %s = %d", name, x.page, page, x.api, resp.StatusCode)
			}
			if page == 200 && (!strings.Contains(html, x.both) || !strings.Contains(body, x.both)) {
				t.Errorf("%s: %q on the page %v, in the API %v: %s", name, x.both, strings.Contains(html, x.both), strings.Contains(body, x.both), body)
			}
			if strings.Contains(body, "hidden-value") {
				t.Errorf("%s shows the content of a request: %s", x.api, body)
			}
		}
	}
	for _, x := range endpoints {
		assertAPIResponseMatchesSchema(t, e, tokens["administrator"], x.api)
	}

	// The calendar counts what ran and what comes for the same day.
	day := time.Now().AddDate(0, 0, 1).Format("2006-01-02")
	_, body := apiRequest(t, e, tokens["viewer"], "GET", "/api/v1/calendar?from="+day+"&to="+day, "", "")
	var list []struct {
		Day           string
		Runs, Planned int
	}
	if err := json.Unmarshal([]byte(body), &list); err != nil || len(list) != 2 || list[0].Day != day || list[0].Runs != 1 || list[0].Planned != 1 {
		t.Errorf("calendar of tomorrow: %v %s", err, body)
	}
	for _, q := range []string{"from=2026-02-01&to=2026-01-31", "from=2026-01-01&to=2026-12-31"} {
		if resp, _ := apiRequest(t, e, tokens["viewer"], "GET", "/api/v1/calendar?"+q, "", ""); resp.StatusCode != 400 {
			t.Errorf("calendar?%s = %d, want 400", q, resp.StatusCode)
		}
	}
}
