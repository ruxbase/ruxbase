package apis_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/AbdullahZaher/ruxbase/apis"
	"github.com/AbdullahZaher/ruxbase/core"
	"github.com/AbdullahZaher/ruxbase/tests"
	"github.com/AbdullahZaher/ruxbase/tools/auth"
	"github.com/AbdullahZaher/ruxbase/tools/filesystem"
	"github.com/AbdullahZaher/ruxbase/tools/types"
	"golang.org/x/oauth2"
)

// ruxbase: single requests whose hooks change and save the record again. Only
// the first write of a request is guarded, the rest behaves as regular saves.

type armEnv struct {
	t     *testing.T
	app   *tests.TestApp
	col   *core.Collection
	id    string
	doc   string
	batch bool
}

func newArmEnv(t *testing.T) *armEnv {
	t.Helper()
	app, err := tests.NewTestApp()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(app.Cleanup)
	app.Settings().Batch.Enabled = true
	app.Settings().Batch.MaxRequests = 10
	app.Settings().Batch.Timeout = 20
	col := core.NewBaseCollection("armed")
	col.Fields.Add(
		&core.NumberField{Name: "n"}, &core.TextField{Name: "title"},
		&core.SelectField{Name: "tags", MaxSelect: 3, Values: []string{"a", "b", "c"}},
		&core.FileField{Name: "doc", MaxSelect: 1, MaxSize: 1000},
	)
	col.UpdateRule = types.Pointer("")
	if err := app.Save(col); err != nil {
		t.Fatal(err)
	}
	r := core.NewRecord(col)
	r.Set("n", 5)
	r.Set("title", "old")
	r.Set("tags", []string{"a"})
	r.Set("doc", armFile("old.txt"))
	if err := app.Save(r); err != nil {
		t.Fatal(err)
	}
	return &armEnv{t: t, app: app, col: col, id: r.Id, doc: r.GetString("doc")}
}

func armFile(name string) *filesystem.File {
	f, _ := filesystem.NewFileFromBytes([]byte("x"), name)
	return f
}

func (env *armEnv) patch(collection, id, body, token string) *core.Record {
	env.t.Helper()
	router, _ := apis.NewRouter(env.app)
	mux, _ := router.BuildMux()
	method, url := "PATCH", "/api/collections/"+collection+"/records/"+id
	if env.batch {
		raw, _ := json.Marshal(map[string]any{"requests": []any{map[string]any{"method": method, "url": url, "body": json.RawMessage(body)}}})
		method, url, body = "POST", "/api/batch", string(raw)
	}
	req := httptest.NewRequest(method, url, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", token)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		env.t.Fatal(rec.Code, rec.Body.String())
	}
	s, err := env.app.FindRecordById(collection, id)
	if err != nil {
		env.t.Fatal(err)
	}
	return s
}

func (env *armEnv) fileExists(name string) bool {
	_, err := os.Stat(filepath.Join(env.app.DataDir(), "storage", env.col.Id, env.id, name))
	return err == nil
}

func (env *armEnv) onUpdate(fn func(e *core.RecordRequestEvent) error) {
	env.app.OnRecordUpdateRequest("armed").BindFunc(fn)
}

// the hook stores another value after the request, then restores the value of the request.
func TestRecordHookRestoresModifiedValue(t *testing.T) {
	env := newArmEnv(t)
	env.onUpdate(func(e *core.RecordRequestEvent) error {
		if err := e.Next(); err != nil {
			return err
		}
		want := e.Record.GetInt("n") // 6
		for _, v := range []int{0, want} {
			e.Record.Set("n", v)
			if err := env.app.Save(e.Record); err != nil {
				return err
			}
		}
		return nil
	})
	if n := env.patch("armed", env.id, `{"n+":1}`, "").GetInt("n"); n != 6 {
		t.Errorf("stored n=%v, want 6", n)
	}
}

// the hook stores a placeholder first and the resolved value afterwards.
func TestRecordHookSavesPlaceholderFirst(t *testing.T) {
	env := newArmEnv(t)
	env.onUpdate(func(e *core.RecordRequestEvent) error {
		want := e.Record.GetInt("n") // 6
		e.Record.Set("n", 100)
		if err := env.app.Save(e.Record); err != nil {
			return err
		}
		e.Record.Set("n", want)
		return e.Next()
	})
	if n := env.patch("armed", env.id, `{"n+":1}`, "").GetInt("n"); n != 6 {
		t.Errorf("stored n=%v, want 6", n)
	}
}

// a value set after a save inside a transaction is replaced when the transaction commits.
func TestRecordValueSetBeforeCommitIsKept(t *testing.T) {
	env := newArmEnv(t)
	env.onUpdate(func(e *core.RecordRequestEvent) error {
		if err := e.Next(); err != nil {
			return err
		}
		err := env.app.RunInTransaction(func(txApp core.App) error {
			e.Record.Set("title", "x")
			if err := txApp.Save(e.Record); err != nil {
				return err
			}
			e.Record.Set("tags", []string{"a"}) // undo the submitted modifier
			return nil
		})
		if err != nil {
			return err
		}
		return env.app.Save(e.Record)
	})
	if v := env.patch("armed", env.id, `{"tags+":"b"}`, "").GetStringSlice("tags"); len(v) != 1 {
		t.Errorf("stored tags=%v, want [a]", v)
	}
}

// the hook changes the email back, both changes refresh the token key.
func TestRecordEmailChangedBackByHook(t *testing.T) {
	env := newArmEnv(t)
	su, _ := env.app.FindAuthRecordByEmail(core.CollectionNameSuperusers, "test@example.com")
	token, _ := su.NewAuthToken()
	user, _ := env.app.FindAuthRecordByEmail("users", "test@example.com")
	key := ""
	env.app.OnRecordUpdateRequest("users").BindFunc(func(e *core.RecordRequestEvent) error {
		if err := e.Next(); err != nil {
			return err
		}
		key = e.Record.TokenKey() // of the other email
		e.Record.SetEmail("test@example.com")
		return env.app.Save(e.Record)
	})
	s := env.patch("users", user.Id, `{"email":"other@example.com"}`, token)
	if s.Email() != "test@example.com" {
		t.Error("email", s.Email())
	}
	if s.TokenKey() == key {
		t.Error("the second email change didn't refresh the token key")
	}
}

// the request removes the file, the hook restores the old name (rejected on main).
func TestRecordRemovedFileNameIsRejected(t *testing.T) {
	env := newArmEnv(t)
	env.onUpdate(func(e *core.RecordRequestEvent) error {
		if err := e.Next(); err != nil {
			return err
		}
		e.Record.Set("doc", env.doc)
		if err := env.app.Save(e.Record); err == nil {
			t.Error("a removed file name was accepted")
		}
		return nil
	})
	s := env.patch("armed", env.id, `{"doc":""}`, "")
	if name := s.GetString("doc"); name != "" && !env.fileExists(name) {
		t.Errorf("the record names the deleted file %q", name)
	}
}

// progress saves in the batch transaction, a generated file in the last one and a save in the
// success hook. The row remembered by a progress save replaces the committed file name in memory,
// and the next save stores the old name again. Both files are then gone.
func TestRecordBatchKeepsLastSavedFile(t *testing.T) {
	env := newArmEnv(t)
	env.batch = true
	env.onUpdate(func(e *core.RecordRequestEvent) error {
		for i := range 2 {
			e.Record.Set("n", i+1)
			if err := e.App.Save(e.Record); err != nil {
				return err
			}
		}
		e.Record.Set("doc", armFile("generated.txt"))
		return e.Next()
	})
	busy, calls := false, 0
	env.app.OnRecordAfterUpdateSuccess("armed").BindFunc(func(e *core.RecordEvent) error {
		if busy {
			return e.Next()
		}
		busy = true
		defer func() { busy = false }()
		calls++
		e.Record.Set("n", 10+calls)
		if err := env.app.Save(e.Record); err != nil {
			t.Error(err)
		}
		return e.Next()
	})
	s := env.patch("armed", env.id, `{"title":"new"}`, "")
	name := s.GetString("doc")
	if !strings.HasPrefix(name, "generated") || !env.fileExists(name) {
		t.Errorf("calls=%d stored doc=%q exists=%v, want the generated file", calls, name, env.fileExists(name))
	}
}

// a clone was saved, then the hook rejects the submitted value on e.Record.
func TestRecordHookRevertsAfterCloneSave(t *testing.T) {
	env := newArmEnv(t)
	env.onUpdate(func(e *core.RecordRequestEvent) error {
		if err := env.app.Save(e.Record.Clone()); err != nil {
			return err
		}
		e.Record.Set("title", e.Record.Original().GetString("title"))
		return e.Next()
	})
	if v := env.patch("armed", env.id, `{"title":"new"}`, "").GetString("title"); v != "old" {
		t.Errorf("stored title=%q, want old", v)
	}
}

// Original() keeps the loaded state in the hooks of a second save.
func TestRecordOriginalAfterSecondSave(t *testing.T) {
	env := newArmEnv(t)
	env.onUpdate(func(e *core.RecordRequestEvent) error {
		if err := e.Next(); err != nil {
			return err
		}
		if err := env.app.Save(e.Record); err != nil {
			return err
		}
		if n, doc := e.Record.Original().GetInt("n"), e.Record.Original().GetString("doc"); n != 5 || doc != env.doc {
			t.Errorf("Original() n=%d doc=%q, want 5 and %q", n, doc, env.doc)
		}
		return nil
	})
	env.patch("armed", env.id, `{"n+":1,"doc":""}`, "")
}

// Hooks that supply e.Record: created or saved by the hook itself.
func TestRecordOAuth2HookSuppliesRecord(t *testing.T) {
	kinds := map[string]func(t *testing.T, app core.App, col *core.Collection) *core.Record{
		"created": func(t *testing.T, app core.App, col *core.Collection) *core.Record {
			r := core.NewRecord(col)
			r.SetEmail("armednew@example.com")
			r.SetRandomPassword()
			if err := app.Save(r); err != nil {
				t.Fatal(err)
			}
			return r
		},
		"email saved": func(t *testing.T, app core.App, col *core.Collection) *core.Record {
			r, _ := app.FindAuthRecordByEmail("users", "test@example.com")
			r.SetEmail("armednew@example.com")
			if err := app.Save(r); err != nil {
				t.Fatal(err)
			}
			return r
		},
	}
	for name, supply := range kinds {
		t.Run(name, func(t *testing.T) {
			app, err := tests.NewTestApp()
			if err != nil {
				t.Fatal(err)
			}
			defer app.Cleanup()
			col, _ := app.FindCollectionByNameOrId("users")
			clientID := registerOAuth2Mock(t, func() *oauth2MockProvider {
				return &oauth2MockProvider{
					AuthUser: &auth.AuthUser{Id: "armed_id", Email: "armednew@example.com"},
					Token:    &oauth2.Token{AccessToken: "abc"},
				}
			})
			col.MFA.Enabled = false
			col.OAuth2.Enabled = true
			col.OAuth2.Providers = []core.OAuth2ProviderConfig{{Name: "test", ClientId: clientID, ClientSecret: "x"}}
			if err := app.Save(col); err != nil {
				t.Fatal(err)
			}
			app.OnRecordAuthWithOAuth2Request().BindFunc(func(e *core.RecordAuthWithOAuth2RequestEvent) error {
				e.Record = supply(t, e.App, e.Collection)
				return e.Next()
			})
			router, _ := apis.NewRouter(app)
			mux, _ := router.BuildMux()
			req := httptest.NewRequest("POST", "/api/collections/users/auth-with-oauth2", strings.NewReader(`{"provider":"test","code":"1","redirectURL":"https://example.com"}`))
			req.Header.Set("Content-Type", "application/json")
			res := httptest.NewRecorder()
			mux.ServeHTTP(res, req)
			r, err := app.FindAuthRecordByEmail("users", "armednew@example.com")
			if err != nil {
				t.Fatal(err)
			}
			if res.Code != 200 || !r.Verified() {
				t.Errorf("status %d verified=%v: %s", res.Code, r.Verified(), res.Body.String())
			}
		})
	}
}

// Another instance writes in a transaction, the armed write applies the modifier
// on top of it, the hook adds one more and everything is rolled back.
func TestRecordRolledBackModifier(t *testing.T) {
	env := newArmEnv(t)
	env.onUpdate(func(e *core.RecordRequestEvent) error {
		abort := errors.New("abort")
		err := env.app.RunInTransaction(func(txApp core.App) error {
			o, err := txApp.FindRecordById("armed", env.id)
			if err != nil {
				return err
			}
			o.Set("n", 100)
			if err := txApp.Save(o); err != nil {
				return err
			}
			if err := txApp.Save(e.Record); err != nil {
				return err
			}
			e.Record.Set("n+", 1)
			return abort
		})
		if !errors.Is(err, abort) {
			return err
		}
		return e.Next()
	})
	if n := env.patch("armed", env.id, `{"n+":1}`, "").GetInt("n"); n != 7 {
		t.Errorf("stored n=%d, want 7 (5 + the request + the hook)", n)
	}
}

// The same with a clone that is taken in the transaction and saved after it.
func TestRecordRolledBackModifierInClone(t *testing.T) {
	env := newArmEnv(t)
	env.onUpdate(func(e *core.RecordRequestEvent) error {
		abort := errors.New("abort")
		err := env.app.RunInTransaction(func(txApp core.App) error {
			o, err := txApp.FindRecordById("armed", env.id)
			if err != nil {
				return err
			}
			o.Set("n", 100)
			if err := txApp.Save(o); err != nil {
				return err
			}
			if err := txApp.Save(e.Record); err != nil {
				return err
			}
			e.Record = e.Record.Clone()
			return abort
		})
		if !errors.Is(err, abort) {
			return err
		}
		return e.Next()
	})
	if n := env.patch("armed", env.id, `{"n+":1}`, "").GetInt("n"); n != 6 {
		t.Errorf("stored n=%d, want 6", n)
	}
}

// A hook saves a clone in a goroutine while the request saves and both wait for
// the row lock. The modifier is applied once.
func TestRecordCloneSavedInParallel(t *testing.T) {
	env := newArmEnv(t)
	env.onUpdate(func(e *core.RecordRequestEvent) error {
		clone := e.Record.Clone()
		done := make(chan error, 2)
		err := env.app.RunInTransaction(func(txApp core.App) error {
			if _, err := txApp.DB().NewQuery("SELECT id FROM armed FOR UPDATE").Execute(); err != nil {
				return err
			}
			go func() { done <- env.app.Save(clone) }()
			go func() { done <- env.app.Save(e.Record) }()
			time.Sleep(500 * time.Millisecond)
			return nil
		})
		return errors.Join(err, <-done, <-done)
	})
	if n := env.patch("armed", env.id, `{"n+":1}`, "").GetInt("n"); n != 6 {
		t.Errorf("stored n=%d, want 6", n)
	}
}

// A loaded record that is deleted and created again with the same instance saves
// as a regular one.
func TestRecordRecreatedSavesAllFields(t *testing.T) {
	env := newArmEnv(t)
	r, _ := env.app.FindAuthRecordByEmail("users", "test@example.com")
	old := r.GetString("name")
	if err := env.app.Delete(r); err != nil {
		t.Fatal(err)
	}
	r.MarkAsNew()
	r.Set("name", "changed")
	r.SetVerified(true)
	if err := env.app.Save(r); err != nil {
		t.Fatal(err)
	}
	r.Set("name", old)
	r.SetVerified(false)
	if err := env.app.RevokeUserSession(r); err != nil {
		t.Fatal(err)
	}
	s, _ := env.app.FindRecordById("users", r.Id)
	if s.GetString("name") != old || s.Verified() {
		t.Errorf("stored name=%q verified=%v, want %q false", s.GetString("name"), s.Verified(), old)
	}
}

// A hook saves a request upload in a transaction that is rolled back. The
// request must not succeed without the file.
func TestRecordRolledBackUploadIsNotDropped(t *testing.T) {
	env := newArmEnv(t)
	env.onUpdate(func(e *core.RecordRequestEvent) error {
		rollback := errors.New("rollback")
		err := e.App.RunInTransaction(func(tx core.App) error {
			if err := tx.Save(e.Record); err != nil {
				return err
			}
			return rollback
		})
		if !errors.Is(err, rollback) {
			return err
		}
		return e.Next()
	})
	router, err := apis.NewRouter(env.app)
	if err != nil {
		t.Fatal(err)
	}
	mux, err := router.BuildMux()
	if err != nil {
		t.Fatal(err)
	}
	form := &bytes.Buffer{}
	writer := multipart.NewWriter(form)
	if err := writer.WriteField("title", "new"); err != nil {
		t.Fatal(err)
	}
	part, err := writer.CreateFormFile("doc+", "new.txt")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := part.Write([]byte("x")); err != nil {
		t.Fatal(err)
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest("PATCH", "/api/collections/armed/records/"+env.id, form)
	req.Header.Set("Content-Type", writer.FormDataContentType())
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)

	stored, err := env.app.FindRecordById("armed", env.id)
	if err != nil {
		t.Fatal(err)
	}
	// the file of the rolled back save is gone, so the request has to fail
	if rec.Code != 400 || stored.GetString("doc") != env.doc || stored.GetString("title") != "old" {
		t.Fatalf("status %d doc %q title %q: %s", rec.Code, stored.GetString("doc"), stored.GetString("title"), rec.Body)
	}
}
