package apis_test

// ruxbase: the identity columns that a save didn't change are kept, also for the
// saves that hooks make during a request

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/AbdullahZaher/ruxbase/apis"
	"github.com/AbdullahZaher/ruxbase/core"
	"github.com/AbdullahZaher/ruxbase/tests"
)

type identityAPI struct {
	t   *testing.T
	app *tests.TestApp
	mux http.Handler
}

func newIdentityAPI(t *testing.T) *identityAPI {
	t.Helper()
	app, err := tests.NewTestApp()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(app.Cleanup)

	collection, err := app.FindCollectionByNameOrId("users")
	if err != nil {
		t.Fatal(err)
	}
	collection.MFA.Enabled = false
	collection.PasswordAuth.Enabled = true
	if err := app.Save(collection); err != nil {
		t.Fatal(err)
	}

	router, err := apis.NewRouter(app)
	if err != nil {
		t.Fatal(err)
	}
	mux, err := router.BuildMux()
	if err != nil {
		t.Fatal(err)
	}

	return &identityAPI{t: t, app: app, mux: mux}
}

func (a *identityAPI) request(method, path, token, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, "/api/collections/users/"+path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	if token != "" {
		req.Header.Set("Authorization", token)
	}
	res := httptest.NewRecorder()
	a.mux.ServeHTTP(res, req)
	return res
}

// login returns the token and the record id of a password login.
func (a *identityAPI) login(password string) (string, string) {
	a.t.Helper()
	res := a.request(http.MethodPost, "auth-with-password", "",
		`{"identity":"test@example.com","password":"`+password+`"}`)
	if res.Code != http.StatusOK {
		a.t.Fatalf("login: %d %s", res.Code, res.Body)
	}
	var result struct {
		Token  string `json:"token"`
		Record struct {
			Id string `json:"id"`
		} `json:"record"`
	}
	if err := json.Unmarshal(res.Body.Bytes(), &result); err != nil {
		a.t.Fatal(err)
	}
	return result.Token, result.Record.Id
}

func (a *identityAPI) refresh(token string) int {
	return a.request(http.MethodPost, "auth-refresh", token, "").Code
}

func TestRecordIdentityRequests(t *testing.T) {
	t.Run("update of another field keeps the session", func(t *testing.T) {
		a := newIdentityAPI(t)
		token, id := a.login("1234567890")

		res := a.request(http.MethodPatch, "records/"+id, token, `{"name":"new name"}`)
		if res.Code != http.StatusOK {
			t.Fatalf("update: %d %s", res.Code, res.Body)
		}
		if code := a.refresh(token); code != http.StatusOK {
			t.Errorf("refresh: %d", code)
		}
	})

	t.Run("password change", func(t *testing.T) {
		a := newIdentityAPI(t)
		token, id := a.login("1234567890")

		res := a.request(http.MethodPatch, "records/"+id, token,
			`{"oldPassword":"1234567890","password":"Changed!2026-1","passwordConfirm":"Changed!2026-1"}`)
		if res.Code != http.StatusOK {
			t.Fatalf("update: %d %s", res.Code, res.Body)
		}
		if code := a.refresh(token); code != http.StatusUnauthorized {
			t.Errorf("expected the earlier token to be refused, got %d", code)
		}
		changed, _ := a.login("Changed!2026-1")
		if code := a.refresh(changed); code != http.StatusOK {
			t.Errorf("refresh: %d", code)
		}
	})

	t.Run("a second save by a hook after a revocation", func(t *testing.T) {
		a := newIdentityAPI(t)
		token, id := a.login("1234567890")

		a.app.OnRecordUpdateRequest("users").BindFunc(func(e *core.RecordRequestEvent) error {
			if err := e.Next(); err != nil {
				return err
			}
			other, err := e.App.FindRecordById("users", e.Record.Id)
			if err != nil {
				return err
			}
			if err := e.App.RevokeUserSession(other); err != nil {
				return err
			}
			e.Record.Set("name", "from the hook")
			return e.App.Save(e.Record)
		})

		res := a.request(http.MethodPatch, "records/"+id, token, `{"name":"new name"}`)
		if res.Code != http.StatusOK {
			t.Fatalf("update: %d %s", res.Code, res.Body)
		}
		if code := a.refresh(token); code != http.StatusUnauthorized {
			t.Errorf("expected the token to be refused, got %d", code)
		}
	})
}
