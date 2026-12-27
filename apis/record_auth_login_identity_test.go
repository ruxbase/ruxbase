package apis_test

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"github.com/AbdullahZaher/ruxbase/apis"
	"github.com/AbdullahZaher/ruxbase/core"
	"github.com/AbdullahZaher/ruxbase/tools/auth"
	"golang.org/x/oauth2"
)

type loginIdentity struct {
	email, password, tokenKey string
	verified                  bool
}

func identityOf(record *core.Record) loginIdentity {
	return loginIdentity{record.Email(), record.GetString("password:hash"), record.TokenKey(), record.Verified()}
}

// request sends the login of the kind and returns the response.
func (env *loginEnv) request(kind, refreshToken string) *httptest.ResponseRecorder {
	path, body := map[string]string{
		"otp":      "auth-with-otp",
		"password": "auth-with-password",
		"oauth2":   "auth-with-oauth2",
		"refresh":  "auth-refresh",
	}[kind], map[string]string{
		"otp":      `{"otpId":"` + env.otp.Id + `","password":"123456"}`,
		"password": `{"identity":"test@example.com","password":"1234567890"}`,
		"oauth2":   `{"provider":"test","code":"123","redirectURL":"http://localhost"}`,
	}[kind]
	req := httptest.NewRequest(http.MethodPost, "/api/collections/users/"+path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	if kind == "refresh" {
		req.Header.Set("Authorization", refreshToken)
	}
	res := httptest.NewRecorder()
	env.mux.ServeHTTP(res, req)
	return res
}

// loginEnv is one app per login kind, whose account is reset before each case.
type loginEnv struct {
	*otpStepEnv
	mux http.Handler

	// the steps of the current case
	onAuth   func(e *core.RecordAuthRequestEvent) error
	onBefore func(app core.App, record *core.Record) error
	onAfter  func(app core.App, record *core.Record) error
}

func newLoginEnv(t *testing.T) *loginEnv {
	t.Helper()
	env := &loginEnv{otpStepEnv: newOTPStepEnv(t, false)}
	collection, err := env.app.FindCollectionByNameOrId("users")
	if err != nil {
		t.Fatal(err)
	}
	collection.PasswordAuth.Enabled = true
	collection.OAuth2.Enabled = true
	collection.OAuth2.Providers = []core.OAuth2ProviderConfig{{
		Name: "test",
		ClientId: registerOAuth2Mock(t, func() *oauth2MockProvider {
			return &oauth2MockProvider{
				AuthUser: &auth.AuthUser{Id: "identity-oauth2", Email: "test@example.com"},
				Token:    &oauth2.Token{AccessToken: "abc"},
			}
		}),
		ClientSecret: "secret",
	}}
	if err := env.app.Save(collection); err != nil {
		t.Fatal(err)
	}

	env.app.OnRecordAuthRequest("users").BindFunc(func(e *core.RecordAuthRequestEvent) error {
		if env.onAuth != nil {
			if err := env.onAuth(e); err != nil {
				return err
			}
		}
		return e.Next()
	})
	around := func(app core.App, record *core.Record, next func() error) error {
		if env.onBefore != nil {
			if err := env.onBefore(app, record); err != nil {
				return err
			}
		}
		if err := next(); err != nil {
			return err
		}
		if env.onAfter != nil {
			return env.onAfter(app, record)
		}
		return nil
	}
	env.app.OnRecordAuthWithPasswordRequest("users").BindFunc(func(e *core.RecordAuthWithPasswordRequestEvent) error {
		return around(e.App, e.Record, e.Next)
	})
	env.app.OnRecordAuthWithOTPRequest("users").BindFunc(func(e *core.RecordAuthWithOTPRequestEvent) error {
		return around(e.App, e.Record, e.Next)
	})
	env.app.OnRecordAuthWithOAuth2Request("users").BindFunc(func(e *core.RecordAuthWithOAuth2RequestEvent) error {
		return around(e.App, e.Record, e.Next)
	})
	env.app.OnRecordAuthRefreshRequest("users").BindFunc(func(e *core.RecordAuthRefreshRequestEvent) error {
		return around(e.App, e.Record, e.Next)
	})

	router, err := apis.NewRouter(env.app)
	if err != nil {
		t.Fatal(err)
	}
	if env.mux, err = router.BuildMux(); err != nil {
		t.Fatal(err)
	}

	return env
}

// reset restores the unverified account with a new OTP and returns a token of it.
func (env *loginEnv) reset(t *testing.T) string {
	t.Helper()
	env.onAuth, env.onBefore, env.onAfter = nil, nil, nil
	env.app.Store().Remove("__pbRateLimiters__") // the OTP attempts are limited per account
	record := env.stored(t)
	if err := env.app.DeleteAllExternalAuthsByRecord(record); err != nil {
		t.Fatal(err)
	}
	if err := env.app.DeleteAllOTPsByRecord(record); err != nil {
		t.Fatal(err)
	}
	record.SetEmail("test@example.com")
	record.SetPassword("1234567890")
	record.SetVerified(false)
	record.Set("name", "reset")
	if err := env.app.Save(record); err != nil {
		t.Fatal(err)
	}
	otp := core.NewOTP(env.app)
	otp.SetCollectionRef(record.Collection().Id)
	otp.SetRecordRef(record.Id)
	otp.SetPassword("123456")
	otp.SetSentTo(record.Email())
	if err := env.app.Save(otp); err != nil {
		t.Fatal(err)
	}
	env.otp = otp

	token, err := env.stored(t).NewAuthToken()
	if err != nil {
		t.Fatal(err)
	}
	return token
}

func (env *loginEnv) validToken(res *httptest.ResponseRecorder) bool {
	var body struct{ Token string }
	if json.Unmarshal(res.Body.Bytes(), &body) != nil || body.Token == "" {
		return false
	}
	_, err := env.app.FindAuthRecordByToken(body.Token, core.TokenTypeAuth)
	return err == nil
}

var concurrentChanges = map[string]func(record *core.Record){
	"email change":     func(r *core.Record) { r.SetEmail("concurrent@example.com") },
	"password change":  func(r *core.Record) { r.SetPassword("concurrent-password") },
	"token key change": func(r *core.Record) { r.RefreshTokenKey() },
}

// change changes the account from elsewhere and returns what is stored.
func (env *loginEnv) change(t *testing.T, change func(*core.Record)) (loginIdentity, error) {
	other := env.stored(t)
	change(other)
	if err := env.app.Save(other); err != nil {
		return loginIdentity{}, err
	}
	return identityOf(env.stored(t)), nil
}

var loginKinds = []string{"otp", "password", "oauth2", "refresh"}

// A login hook saves the record of the login after the account was changed
// elsewhere: the changed values stay, and a save of the identity fails.
func TestLoginHookSaveKeepsChangedIdentity(t *testing.T) {
	saves := map[string]func(app core.App, record *core.Record) error{
		"once": func(app core.App, record *core.Record) error {
			record.Set("name", "hooked")
			return app.Save(record)
		},
		"twice": func(app core.App, record *core.Record) error {
			record.Set("name", "first")
			if err := app.Save(record); err != nil {
				return err
			}
			record.Set("name", "hooked")
			return app.Save(record)
		},
		"clone": func(app core.App, record *core.Record) error {
			clone := record.Clone()
			clone.Set("name", "hooked")
			return app.Save(clone)
		},
		"fresh": func(app core.App, record *core.Record) error {
			fresh := record.Fresh()
			fresh.Set("name", "hooked")
			return app.Save(fresh)
		},
		"transaction": func(app core.App, record *core.Record) error {
			return app.RunInTransaction(func(txApp core.App) error {
				record.Set("name", "first")
				if err := txApp.Save(record); err != nil {
					return err
				}
				record.Set("name", "hooked")
				return txApp.Save(record)
			})
		},
		"changes the email": func(app core.App, record *core.Record) error {
			record.Set("name", "hooked")
			record.SetEmail("hook@example.com")
			return app.Save(record)
		},
	}

	for _, kind := range loginKinds {
		t.Run(kind, func(t *testing.T) {
			t.Parallel()
			env := newLoginEnv(t)
			for changeName, change := range concurrentChanges {
				for saveName, save := range saves {
					t.Run(changeName+"/"+saveName, func(t *testing.T) {
						earlier := env.reset(t)
						var changed loginIdentity
						env.onAuth = func(e *core.RecordAuthRequestEvent) (err error) {
							if changed, err = env.change(t, change); err != nil {
								return err
							}
							return save(e.App, e.Record)
						}

						res := env.request(kind, earlier)

						status, name := http.StatusOK, "hooked"
						if saveName == "changes the email" {
							status, name = http.StatusBadRequest, "reset"
						}
						if res.Code != status {
							t.Fatalf("status %d: %s", res.Code, res.Body.String())
						}
						record := env.stored(t)
						if stored := identityOf(record); stored != changed {
							t.Errorf("stored %+v, expected %+v", stored, changed)
						}
						if got := record.GetString("name"); got != name {
							t.Errorf("name %q", got)
						}
						if _, err := env.app.FindAuthRecordByToken(earlier, core.TokenTypeAuth); err == nil || env.validToken(res) {
							t.Error("expected no valid token")
						}
					})
				}
			}
		})
	}
}

// The hook changes the email before or after the token is signed, and the
// account was changed elsewhere: no usable token is issued.
func TestLoginRequestHookCantReviveChangedAccount(t *testing.T) {
	for _, kind := range loginKinds {
		t.Run(kind, func(t *testing.T) {
			t.Parallel()
			env := newLoginEnv(t)
			for changeName, change := range concurrentChanges {
				for _, before := range []bool{true, false} {
					t.Run(changeName+"/before="+strconv.FormatBool(before), func(t *testing.T) {
						earlier := env.reset(t)
						var changed loginIdentity
						var saveErr error
						hook := func(app core.App, record *core.Record) (err error) {
							if changed, err = env.change(t, change); err != nil {
								return err
							}
							record.SetEmail("hook@example.com")
							saveErr = app.Save(record)
							return saveErr
						}
						if before {
							env.onBefore = hook
						} else {
							env.onAfter = hook
						}

						res := env.request(kind, earlier)

						if !errors.Is(saveErr, core.ErrRecordChanged) {
							t.Errorf("save of the hook: %v", saveErr)
						}
						if before && res.Code != http.StatusBadRequest {
							t.Errorf("status %d: %s", res.Code, res.Body.String())
						}
						if stored := identityOf(env.stored(t)); stored != changed {
							t.Errorf("stored %+v, expected %+v", stored, changed)
						}
						if env.validToken(res) {
							t.Errorf("valid token: %s", res.Body.String())
						}
					})
				}
			}
		})
	}
}

// Without a concurrent change the hook's own changes of the identity are stored,
// also twice, after a rollback, and the response token is valid.
func TestLoginRequestHookOwnIdentityChanges(t *testing.T) {
	email := func(app core.App, record *core.Record, value string) error {
		record.SetEmail(value)
		return app.Save(record)
	}
	cases := map[string]func(app core.App, record *core.Record) error{
		"twice": func(app core.App, record *core.Record) error {
			if err := email(app, record, "first@example.com"); err != nil {
				return err
			}
			return email(app, record, "hook@example.com")
		},
		"twice in a transaction": func(app core.App, record *core.Record) error {
			return app.RunInTransaction(func(txApp core.App) error {
				if err := email(txApp, record, "first@example.com"); err != nil {
					return err
				}
				return email(txApp, record, "hook@example.com")
			})
		},
		"after a rollback": func(app core.App, record *core.Record) error {
			rollback := errors.New("rollback")
			err := app.RunInTransaction(func(txApp core.App) error {
				if err := email(txApp, record, "first@example.com"); err != nil {
					return err
				}
				return rollback
			})
			if !errors.Is(err, rollback) {
				return err
			}
			return email(app, record, "hook@example.com")
		},
	}

	for _, kind := range loginKinds {
		t.Run(kind, func(t *testing.T) {
			t.Parallel()
			env := newLoginEnv(t)
			for name, save := range cases {
				t.Run(name, func(t *testing.T) {
					earlier := env.reset(t)
					env.onBefore = save

					res := env.request(kind, earlier)

					if res.Code != http.StatusOK {
						t.Fatalf("status %d: %s", res.Code, res.Body.String())
					}
					if got := env.stored(t).Email(); got != "hook@example.com" {
						t.Errorf("email %q", got)
					}
					if !env.validToken(res) {
						t.Errorf("invalid token: %s", res.Body.String())
					}
				})
			}
		})
	}
}

// The verification of an OTP login fails if the account changed, and so does the login.
func TestRecordOTPChangedAccountFailsTheLogin(t *testing.T) {
	env := newOTPStepEnv(t, false)
	authRequests := 0
	env.app.OnRecordAuthRequest("users").BindFunc(func(e *core.RecordAuthRequestEvent) error {
		authRequests++
		return e.Next()
	})
	env.app.OnRecordAuthWithOTPRequest().BindFunc(func(e *core.RecordAuthWithOTPRequestEvent) error {
		other := env.stored(t)
		other.SetEmail("changed@example.com")
		if err := env.app.Save(other); err != nil {
			return err
		}
		return e.Next()
	})

	res := env.login(t)

	if res.Code != http.StatusBadRequest || !strings.Contains(res.Body.String(), "Invalid or expired OTP") {
		t.Errorf("status %d: %s", res.Code, res.Body.String())
	}
	if strings.Contains(res.Body.String(), "token") || authRequests != 0 {
		t.Errorf("unexpected auth response (%d auth requests): %s", authRequests, res.Body.String())
	}
	if env.stored(t).Verified() {
		t.Error("the changed email was verified")
	}
}
