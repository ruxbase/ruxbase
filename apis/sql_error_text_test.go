// Regression tests: the RPC and table gateway endpoints don't return the raw
// database errors to non-superusers.

package apis_test

import (
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/AbdullahZaher/ruxbase/core"
)

func sqlErrorCall(t *testing.T, method, url, token, body string) (int, string) {
	t.Helper()
	req, err := http.NewRequest(method, url, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	if token != "" {
		req.Header.Set("Authorization", token)
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	out, err := io.ReadAll(res.Body)
	if err != nil {
		t.Fatal(err)
	}
	return res.StatusCode, string(out)
}

func TestSQLEndpointsHideDatabaseErrors(t *testing.T) {
	n := rtNodes(t, 1, false)[0]

	exec := func(query string) {
		t.Helper()
		if _, err := n.app.DB().NewQuery(query).Execute(); err != nil {
			t.Fatal(err)
		}
	}
	exec(`CREATE FUNCTION public.err_fail(v text) RETURNS int LANGUAGE sql AS 'SELECT v::int'`)
	exec(`CREATE FUNCTION public.err_fail_set(v text) RETURNS SETOF int LANGUAGE sql AS 'SELECT v::int'`)
	open := ""
	for _, name := range []string{"err_fail", "err_fail_set"} {
		if _, err := n.app.ExposeRPCFunction(core.ExposeFunctionOptions{FunctionName: name, AccessRule: &open}); err != nil {
			t.Fatal(err)
		}
	}

	col := core.NewBaseCollection("err_items")
	col.ListRule, col.CreateRule, col.DeleteRule = &open, &open, &open
	col.Fields.Add(&core.TextField{Name: "title"})
	if err := n.app.Save(col); err != nil {
		t.Fatal(err)
	}
	exec(`ALTER TABLE err_items ADD CONSTRAINT err_items_hidden_check CHECK (title <> 'bad')`)
	user, err := n.app.FindAuthRecordByEmail("users", "test@example.com")
	if err != nil {
		t.Fatal(err)
	}
	userToken, err := user.NewAuthToken()
	if err != nil {
		t.Fatal(err)
	}
	superuser, err := n.app.FindAuthRecordByEmail(core.CollectionNameSuperusers, "test@example.com")
	if err != nil {
		t.Fatal(err)
	}
	superToken, err := superuser.NewAuthToken()
	if err != nil {
		t.Fatal(err)
	}

	bulk := n.url + "/api/ruxbase/sql/tables/err_items/bulk"
	rpc := n.url + "/api/ruxbase/rpc/"
	leaks := []string{"SQLSTATE", "ERROR:", "err_items_hidden_check", "invalid input syntax", "leak-marker"}

	failures := []struct{ name, token, url, body string }{
		{"rpc scalar", "", rpc + "err_fail", `{"v":"leak-marker"}`},
		{"rpc set", "", rpc + "err_fail_set", `{"v":"leak-marker"}`},
		{"rpc authenticated", userToken, rpc + "err_fail", `{"v":"leak-marker"}`},
		{"bulk insert", userToken, bulk, `[{"title":"bad"}]`},
	}
	for _, f := range failures {
		code, body := sqlErrorCall(t, http.MethodPost, f.url, f.token, f.body)
		if code != http.StatusBadRequest {
			t.Errorf("%s: status %d %s", f.name, code, body)
		}
		for _, leak := range leaks {
			if strings.Contains(body, leak) {
				t.Errorf("%s: response contains %q: %s", f.name, leak, body)
			}
		}
	}

	// the messages written for the caller are kept
	intended := []struct{ name, method, token, url, body, want string }{
		{"missing argument", http.MethodPost, "", rpc + "err_fail", `{}`, "missing argument"},
		{"unknown column", http.MethodPost, userToken, bulk, `[{"nope":1}]`, "unknown or read-only column"},
		{"unknown sort", http.MethodGet, userToken, n.url + "/api/ruxbase/sql/tables/err_items?sort=nope", "", "unknown sort column"},
		{"unsupported filter", http.MethodGet, userToken, n.url + "/api/ruxbase/sql/tables/err_items?filter=a", "", "filter"},
		{"superuser", http.MethodPost, superToken, rpc + "err_fail", `{"v":"leak-marker"}`, "SQLSTATE"},
		{"superuser bulk", http.MethodPost, superToken, bulk, `[{"title":"bad"}]`, "err_items_hidden_check"},
	}
	for _, c := range intended {
		code, body := sqlErrorCall(t, c.method, c.url, c.token, c.body)
		if code != http.StatusBadRequest || !strings.Contains(strings.ToLower(body), strings.ToLower(c.want)) {
			t.Errorf("%s: expected 400 with %q, got %d %s", c.name, c.want, code, body)
		}
	}

	for _, body := range []string{`{"v":`, `[1]`, `nope`} {
		code, out := sqlErrorCall(t, http.MethodPost, rpc+"err_fail", "", body)
		if code != http.StatusBadRequest || !strings.Contains(out, "Invalid request body") {
			t.Errorf("malformed body %q: expected 400, got %d %s", body, code, out)
		}
	}
}
