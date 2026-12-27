package apis_test

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/AbdullahZaher/ruxbase/apis"
	"github.com/AbdullahZaher/ruxbase/core"
	"github.com/AbdullahZaher/ruxbase/tests"
)

// otpStepEnv is an unverified user with an OTP that was sent to their email.
type otpStepEnv struct {
	app  *tests.TestApp
	user *core.Record
	otp  *core.OTP
}

func newOTPStepEnv(t *testing.T, mfa bool) *otpStepEnv {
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
	collection.MFA.Enabled = mfa
	collection.OTP.Enabled = true
	if err := app.Save(collection); err != nil {
		t.Fatal(err)
	}
	user, err := app.FindAuthRecordByEmail("users", "test@example.com")
	if err != nil {
		t.Fatal(err)
	}
	if user.Verified() {
		t.Fatal("expected an unverified user")
	}
	otp := core.NewOTP(app)
	otp.Id = strings.Repeat("a", 15)
	otp.SetCollectionRef(user.Collection().Id)
	otp.SetRecordRef(user.Id)
	otp.SetPassword("123456")
	otp.SetSentTo(user.Email())
	if err := app.Save(otp); err != nil {
		t.Fatal(err)
	}
	return &otpStepEnv{app, user, otp}
}

func (env *otpStepEnv) login(t *testing.T) *httptest.ResponseRecorder {
	t.Helper()
	router, err := apis.NewRouter(env.app)
	if err != nil {
		t.Fatal(err)
	}
	mux, err := router.BuildMux()
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodPost, "/api/collections/users/auth-with-otp",
		strings.NewReader(`{"otpId":"`+env.otp.Id+`","password":"123456"}`))
	req.Header.Set("Content-Type", "application/json")
	res := httptest.NewRecorder()
	mux.ServeHTTP(res, req)
	return res
}

func (env *otpStepEnv) stored(t *testing.T) *core.Record {
	t.Helper()
	record, err := env.app.FindRecordById("users", env.user.Id)
	if err != nil {
		t.Fatal(err)
	}
	return record
}

// A hook keeps the record in a variable before e.Next() and saves it afterwards:
// the values set by the login stay stored.
func TestRecordOTPHookSavesKeptRecord(t *testing.T) {
	for _, mfa := range []bool{false, true} {
		env := newOTPStepEnv(t, mfa)
		var afterStep *core.Record
		env.app.OnRecordAuthWithOTPRequest().BindFunc(func(e *core.RecordAuthWithOTPRequestEvent) error {
			record := e.Record
			nextErr := e.Next()
			afterStep = env.stored(t)
			record.Set("name", "set by the hook")
			if err := env.app.Save(record); err != nil {
				return err
			}
			return nextErr
		})
		res := env.login(t)
		stored := env.stored(t)

		if !afterStep.Verified() || !stored.Verified() {
			t.Errorf("mfa=%t: verified after the step %t, stored %t", mfa, afterStep.Verified(), stored.Verified())
		}
		if got, want := stored.GetString("password:hash"), afterStep.GetString("password:hash"); got != want {
			t.Errorf("mfa=%t: the password of the step wasn't kept", mfa)
		}
		if stored.TokenKey() != afterStep.TokenKey() {
			t.Errorf("mfa=%t: the token key of the step wasn't kept", mfa)
		}
		if name := stored.GetString("name"); name != "set by the hook" {
			t.Errorf("mfa=%t: name %q", mfa, name)
		}
		if mfa {
			continue // no token yet
		}
		var body struct{ Token string }
		if err := json.Unmarshal(res.Body.Bytes(), &body); err != nil {
			t.Fatal(err)
		}
		if _, err := env.app.FindAuthRecordByToken(body.Token, core.TokenTypeAuth); err != nil {
			t.Errorf("mfa=%t: invalid token in %d response: %v", mfa, res.Code, err)
		}
	}
}

// otpSnapshot is what a login shows of the values set by the verification.
type otpSnapshot struct {
	verified, newPassword, newKey, newUpdated bool
}

func (env *otpStepEnv) snapshot(record *core.Record) otpSnapshot {
	return otpSnapshot{
		verified:    record.Verified(),
		newPassword: record.GetString("password:hash") != env.user.GetString("password:hash"),
		newKey:      record.TokenKey() != env.user.TokenKey(),
		newUpdated:  record.GetString("updated") != env.user.GetString("updated"),
	}
}

type otpResponse struct {
	Token  string
	Record struct {
		Verified bool
		Updated  string
	}
}

// parse reads the response and reports whether its token is valid.
func (env *otpStepEnv) parse(t *testing.T, res *httptest.ResponseRecorder) (otpResponse, bool) {
	t.Helper()
	var body otpResponse
	if err := json.Unmarshal(res.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	_, err := env.app.FindAuthRecordByToken(body.Token, core.TokenTypeAuth)
	return body, err == nil
}

// The email changes during the request: nothing is written and the login
// answers with the record as it was.
func TestRecordOTPChangedEmailKeepsRecord(t *testing.T) {
	for _, mfa := range []bool{false, true} {
		env := newOTPStepEnv(t, mfa)
		// hooks that wrap the error of the save
		env.app.OnRecordUpdate("users").BindFunc(func(e *core.RecordEvent) error {
			if err := e.Next(); err != nil {
				return fmt.Errorf("record hook: %w", err)
			}
			return nil
		})
		env.app.OnModelUpdate("users").BindFunc(func(e *core.ModelEvent) error {
			if err := e.Next(); err != nil {
				return fmt.Errorf("model hook: %w", err)
			}
			return nil
		})
		var before, after map[string]any
		env.app.OnRecordAuthWithOTPRequest().BindFunc(func(e *core.RecordAuthWithOTPRequestEvent) error {
			other := env.stored(t)
			other.SetEmail("changed@example.com")
			if err := env.app.Save(other); err != nil {
				return err
			}
			before = rawFields(e.Record)
			err := e.Next()
			after = rawFields(e.Record)
			return err
		})
		res := env.login(t)

		if !maps.Equal(before, after) {
			t.Errorf("mfa=%t: the record changed:\n%v\n%v", mfa, before, after)
		}
		if env.stored(t).Verified() {
			t.Errorf("mfa=%t: the changed email was verified", mfa)
		}
		if mfa {
			continue
		}
		// the token of the loaded record: the changed email has another key
		body, valid := env.parse(t, res)
		if res.Code != http.StatusOK || body.Record.Verified || body.Record.Updated != env.user.GetString("updated") || valid {
			t.Errorf("status %d, token valid %t, response %+v", res.Code, valid, body.Record)
		}
	}
}

// failOnce binds a hook that rejects the first update, before or after it.
func (env *otpStepEnv) failOnce(afterWrite bool) {
	failed := false
	env.app.OnRecordUpdateExecute("users").BindFunc(func(e *core.RecordEvent) error {
		if failed {
			return e.Next()
		}
		failed = true
		if afterWrite {
			if err := e.Next(); err != nil {
				return err
			}
		}
		return errors.New("rejected")
	})
}

// Other errors of the save can come after the write, so the record of the
// request keeps the new values.
func TestRecordOTPHookErrorKeepsValues(t *testing.T) {
	for _, afterWrite := range []bool{false, true} {
		for _, mfa := range []bool{false, true} {
			env := newOTPStepEnv(t, mfa)
			env.failOnce(afterWrite)
			var record otpSnapshot
			env.app.OnRecordAuthWithOTPRequest().BindFunc(func(e *core.RecordAuthWithOTPRequestEvent) error {
				err := e.Next()
				record = env.snapshot(e.Record)
				return err
			})
			res := env.login(t)
			stored := env.snapshot(env.stored(t))

			// the key is refreshed for the new password, or else by the write
			values := otpSnapshot{verified: true, newPassword: !mfa, newKey: !mfa || afterWrite, newUpdated: afterWrite}
			if record != values {
				t.Errorf("after the write %t, mfa=%t: record %+v", afterWrite, mfa, record)
			}
			want := otpSnapshot{}
			if afterWrite {
				want = values
			}
			if stored != want {
				t.Errorf("after the write %t, mfa=%t: stored %+v", afterWrite, mfa, stored)
			}
			t.Logf("RESULT after=%t mfa=%t status=%d record=%+v stored=%+v", afterWrite, mfa, res.Code, record, stored)
			if mfa {
				continue
			}
			body, valid := env.parse(t, res)
			updated := body.Record.Updated != env.user.GetString("updated")
			t.Logf("RESULT after=%t verified=%t newUpdated=%t validToken=%t", afterWrite, body.Record.Verified, updated, valid)
			if res.Code != http.StatusOK || !body.Record.Verified || updated != afterWrite || valid != afterWrite {
				t.Errorf("after the write %t: status %d, token valid %t, response %+v", afterWrite, res.Code, valid, body.Record)
			}
		}
	}
}

// The save of the step fails after the write and a hook saves the record that it
// has kept: nothing of the step is reverted.
func TestRecordOTPSaveAfterFailedStep(t *testing.T) {
	for _, mfa := range []bool{false, true} {
		env := newOTPStepEnv(t, mfa)
		env.failOnce(true)
		var afterStep otpSnapshot
		env.app.OnRecordAuthWithOTPRequest().BindFunc(func(e *core.RecordAuthWithOTPRequestEvent) error {
			record := e.Record
			nextErr := e.Next()
			afterStep = env.snapshot(env.stored(t))
			record.Set("name", "set by the hook")
			if err := env.app.Save(record); err != nil {
				return err
			}
			return nextErr
		})
		res := env.login(t)
		stored := env.stored(t)

		got := env.snapshot(stored)
		got.newUpdated = afterStep.newUpdated // the save of the hook sets it again
		if !afterStep.verified || got != afterStep {
			t.Errorf("mfa=%t: stored %+v after the step, %+v at the end", mfa, afterStep, got)
		}
		if name := stored.GetString("name"); name != "set by the hook" {
			t.Errorf("mfa=%t: name %q", mfa, name)
		}
		if mfa {
			continue
		}
		if _, valid := env.parse(t, res); !valid {
			t.Errorf("mfa=%t: invalid token in %d response", mfa, res.Code)
		}
	}
}

// rawFields returns the field values of the record in a comparable form.
func rawFields(record *core.Record) map[string]any {
	result := map[string]any{}
	for _, field := range record.Collection().Fields {
		name := field.GetName()
		raw, err := json.Marshal(record.GetRaw(name))
		if err != nil {
			panic(err)
		}
		result[name] = string(raw)
	}
	result["password:hash"] = record.GetString("password:hash")
	return result
}
