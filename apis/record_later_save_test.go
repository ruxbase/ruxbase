package apis_test

// ruxbase: the saves of hooks, after the first one of a request or on a copy of
// its record, don't undo what another request changed

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/AbdullahZaher/ruxbase/apis"
	"github.com/AbdullahZaher/ruxbase/core"
	"github.com/AbdullahZaher/ruxbase/tests"
	"github.com/AbdullahZaher/ruxbase/tools/auth"
	"golang.org/x/oauth2"
)

// other patches the record as a second request, without its hooks.
func (env *armEnv) other(body string) {
	env.t.Helper()
	record, err := env.app.FindRecordById("armed", env.id)
	if err != nil {
		env.t.Fatal(err)
	}
	core.ArmRecordWrite(record)
	record.Set("n", 42)
	record.Set("tags", []string{body})
	if err := env.app.Save(record); err != nil {
		env.t.Fatal(err)
	}
}

func (env *armEnv) expectBoth(s *core.Record) {
	env.t.Helper()
	if s.GetString("title") != "new" || s.GetInt("n") != 42 || strings.Join(s.GetStringSlice("tags"), "") != "b" {
		env.t.Errorf("stored title=%q n=%d tags=%v, want both changes", s.GetString("title"), s.GetInt("n"), s.GetStringSlice("tags"))
	}
}

func TestRecordLaterSaveOfRequestHooks(t *testing.T) {
	hooks := map[string]func(env *armEnv, e *core.RecordRequestEvent) error{
		"clone before next": func(env *armEnv, e *core.RecordRequestEvent) error {
			clone := e.Record.Clone()
			if err := e.App.Save(clone); err != nil {
				return err
			}
			env.other("b")
			return e.Next()
		},
		"next then clone": func(env *armEnv, e *core.RecordRequestEvent) error {
			clone := e.Record.Clone()
			if err := e.Next(); err != nil {
				return err
			}
			env.other("b")
			return e.App.Save(clone)
		},
		"saved again": func(env *armEnv, e *core.RecordRequestEvent) error {
			if err := e.Next(); err != nil {
				return err
			}
			env.other("b")
			return e.App.Save(e.Record)
		},
		"two copies": func(env *armEnv, e *core.RecordRequestEvent) error {
			copies := []*core.Record{e.Record.Clone(), e.Record.Fresh()}
			if err := e.Next(); err != nil {
				return err
			}
			env.other("b")
			for _, c := range copies {
				if err := e.App.Save(c); err != nil {
					return err
				}
			}
			return nil
		},
	}
	for name, hook := range hooks {
		t.Run(name, func(t *testing.T) {
			env := newArmEnv(t)
			env.onUpdate(func(e *core.RecordRequestEvent) error { return hook(env, e) })

			env.expectBoth(env.patch("armed", env.id, `{"title":"new"}`, ""))
		})
	}
}

// a clone saved by the success hook, also in a batch (and its transaction)
func TestRecordLaterSaveOfSuccessHook(t *testing.T) {
	for name, batch := range map[string]bool{"request": false, "batch": true} {
		t.Run(name, func(t *testing.T) {
			env := newArmEnv(t)
			env.batch = batch
			saved := false
			env.app.OnRecordAfterUpdateSuccess("armed").BindFunc(func(e *core.RecordEvent) error {
				if !saved {
					saved = true
					clone := e.Record.Clone()
					env.other("b")
					if err := env.app.Save(clone); err != nil {
						return err
					}
				}
				return e.Next()
			})

			env.expectBoth(env.patch("armed", env.id, `{"title":"new"}`, ""))
		})
	}
}

// inside the batch transaction, with an upsert of an existing record
func TestRecordLaterSaveInBatchUpsert(t *testing.T) {
	env := newArmEnv(t)
	env.onUpdate(func(e *core.RecordRequestEvent) error {
		clone := e.Record.Clone()
		if err := e.Next(); err != nil {
			return err
		}
		if _, err := e.App.DB().NewQuery("UPDATE armed SET n = 42, tags = '[\"b\"]'").Execute(); err != nil {
			return err
		}
		if err := e.App.Save(clone); err != nil {
			return err
		}
		return e.App.Save(e.Record)
	})
	router, _ := apis.NewRouter(env.app)
	mux, _ := router.BuildMux()
	body := `{"requests":[{"method":"PUT","url":"/api/collections/armed/records","body":{"id":"` + env.id + `","title":"new"}}]}`
	req := httptest.NewRequest("POST", "/api/batch", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatal(rec.Code, rec.Body.String())
	}
	s, err := env.app.FindRecordById("armed", env.id)
	if err != nil {
		t.Fatal(err)
	}
	env.expectBoth(s)
}

type hookEnv struct {
	t    *testing.T
	app  *tests.TestApp
	user *core.Record
}

func newHookEnv(t *testing.T) *hookEnv {
	t.Helper()
	app, err := tests.NewTestApp()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(app.Cleanup)
	users, err := app.FindCollectionByNameOrId("users")
	if err != nil {
		t.Fatal(err)
	}
	users.MFA.Enabled, users.OTP.Enabled = false, true
	if err := app.Save(users); err != nil {
		t.Fatal(err)
	}
	user, err := app.FindAuthRecordByEmail("users", "test@example.com")
	if err != nil {
		t.Fatal(err)
	}
	return &hookEnv{t: t, app: app, user: user}
}

// hookSave changes the stored name as another request would and saves the
// record of the hook again.
func (env *hookEnv) hookSave(app core.App, record *core.Record) error {
	other, err := env.app.FindRecordById("users", env.user.Id)
	if err != nil {
		return err
	}
	other.Set("name", "other")
	if err := env.app.Save(other); err != nil {
		return err
	}
	record.SetEmailVisibility(!record.EmailVisibility())
	return app.Save(record)
}

func (env *hookEnv) post(path, body, token string) {
	env.t.Helper()
	router, _ := apis.NewRouter(env.app)
	mux, _ := router.BuildMux()
	req := httptest.NewRequest("POST", "/api/collections/users/"+path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", token)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code >= 300 {
		env.t.Fatal(rec.Code, rec.Body.String())
	}
	stored, err := env.app.FindRecordById("users", env.user.Id)
	if err != nil {
		env.t.Fatal(err)
	}
	if got := stored.GetString("name"); got != "other" {
		env.t.Errorf("stored name=%q, want the one of the other request", got)
	}
}

func (env *hookEnv) token(token string, err error) string {
	env.t.Helper()
	if err != nil {
		env.t.Fatal(err)
	}
	return token
}

func TestRecordLaterSaveOfAuthHooks(t *testing.T) {
	flows := map[string]func(env *hookEnv){
		"password login": func(env *hookEnv) {
			env.app.OnRecordAuthWithPasswordRequest().BindFunc(func(e *core.RecordAuthWithPasswordRequestEvent) error {
				if err := env.hookSave(e.App, e.Record); err != nil {
					return err
				}
				return e.Next()
			})
			env.post("auth-with-password", `{"identity":"test@example.com","password":"1234567890"}`, "")
		},
		"auth refresh": func(env *hookEnv) {
			env.app.OnRecordAuthRefreshRequest().BindFunc(func(e *core.RecordAuthRefreshRequestEvent) error {
				if err := env.hookSave(e.App, e.Record); err != nil {
					return err
				}
				return e.Next()
			})
			env.post("auth-refresh", "", env.token(env.user.NewAuthToken()))
		},
		"otp": func(env *hookEnv) {
			otp := core.NewOTP(env.app)
			otp.SetCollectionRef(env.user.Collection().Id)
			otp.SetRecordRef(env.user.Id)
			otp.SetPassword("123456")
			if err := env.app.Save(otp); err != nil {
				env.t.Fatal(err)
			}
			env.app.OnRecordAuthWithOTPRequest().BindFunc(func(e *core.RecordAuthWithOTPRequestEvent) error {
				if err := env.hookSave(e.App, e.Record); err != nil {
					return err
				}
				return e.Next()
			})
			env.post("auth-with-otp", `{"otpId":"`+otp.Id+`","password":"123456"}`, "")
		},
		"oauth2": func(env *hookEnv) {
			clientID := registerOAuth2Mock(env.t, func() *oauth2MockProvider {
				return &oauth2MockProvider{
					AuthUser: &auth.AuthUser{Id: "later_id", Email: env.user.Email()},
					Token:    &oauth2.Token{AccessToken: "abc"},
				}
			})
			users := env.user.Collection()
			users.OAuth2.Enabled = true
			users.OAuth2.Providers = []core.OAuth2ProviderConfig{{Name: "test", ClientId: clientID, ClientSecret: "x"}}
			if err := env.app.Save(users); err != nil {
				env.t.Fatal(err)
			}
			env.app.OnRecordAuthWithOAuth2Request().BindFunc(func(e *core.RecordAuthWithOAuth2RequestEvent) error {
				if err := e.Next(); err != nil {
					return err
				}
				return env.hookSave(env.app, e.Record)
			})
			env.post("auth-with-oauth2", `{"provider":"test","code":"1","redirectURL":"https://example.com"}`, "")
		},
		"verification": func(env *hookEnv) {
			env.app.OnRecordConfirmVerificationRequest().BindFunc(func(e *core.RecordConfirmVerificationRequestEvent) error {
				if err := e.Next(); err != nil {
					return err
				}
				return env.hookSave(env.app, e.Record)
			})
			env.post("confirm-verification", `{"token":"`+env.token(env.user.NewVerificationToken())+`"}`, "")
		},
		"password reset": func(env *hookEnv) {
			env.app.OnRecordConfirmPasswordResetRequest().BindFunc(func(e *core.RecordConfirmPasswordResetRequestEvent) error {
				if err := e.Next(); err != nil {
					return err
				}
				return env.hookSave(env.app, e.Record)
			})
			body := `{"token":"` + env.token(env.user.NewPasswordResetToken()) + `","password":"Passw0rd!2","passwordConfirm":"Passw0rd!2"}`
			env.post("confirm-password-reset", body, "")
		},
		"email change": func(env *hookEnv) {
			env.app.OnRecordConfirmEmailChangeRequest().BindFunc(func(e *core.RecordConfirmEmailChangeRequestEvent) error {
				if err := e.Next(); err != nil {
					return err
				}
				return env.hookSave(env.app, e.Record)
			})
			token := env.token(env.user.NewEmailChangeToken("changed@example.com"))
			env.post("confirm-email-change", `{"token":"`+token+`","password":"1234567890"}`, "")
		},
	}
	for name, flow := range flows {
		t.Run(name, func(t *testing.T) { flow(newHookEnv(t)) })
	}
}

// a hook can't apply a modifier again after a save with an unknown result
func TestRecordModifierRetryAfterUnknownOutcome(t *testing.T) {
	env := newArmEnv(t)
	exec := func(queries ...string) {
		for _, query := range queries {
			if _, err := env.app.DB().NewQuery(query).Execute(); err != nil {
				t.Fatal(err)
			}
		}
	}
	env.onUpdate(func(e *core.RecordRequestEvent) error {
		exec(
			`CREATE FUNCTION test_commit_fail() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN
			RAISE EXCEPTION 'test' USING ERRCODE = '40003'; END $$`,
			`CREATE CONSTRAINT TRIGGER test_commit_fail AFTER UPDATE ON armed
			DEFERRABLE INITIALLY DEFERRED FOR EACH ROW EXECUTE FUNCTION test_commit_fail()`,
		)
		if err := e.Next(); err == nil {
			t.Error("expected the first save to fail")
		}
		exec("DROP TRIGGER test_commit_fail ON armed")
		return e.App.Save(e.Record)
	})
	router, _ := apis.NewRouter(env.app)
	mux, _ := router.BuildMux()
	req := httptest.NewRequest("PATCH", "/api/collections/armed/records/"+env.id, strings.NewReader(`{"n+":1}`))
	req.Header.Set("Content-Type", "application/json")
	res := httptest.NewRecorder()

	mux.ServeHTTP(res, req)

	body := res.Body.String()
	if res.Code != http.StatusBadRequest || strings.Contains(body, "outcome") || strings.Contains(body, "SQLSTATE") {
		t.Fatalf("expected a plain bad request, got %d: %s", res.Code, body)
	}
	stored, err := env.app.FindRecordById("armed", env.id)
	if err != nil || stored.GetInt("n") != 5 {
		t.Fatalf("expected nothing to be stored, got n=%d (%v)", stored.GetInt("n"), err)
	}
}
