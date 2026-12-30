package apis_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/AbdullahZaher/ruxbase/apis"
	"github.com/AbdullahZaher/ruxbase/core"
	"github.com/AbdullahZaher/ruxbase/tests"
	"github.com/AbdullahZaher/ruxbase/tools/inflector"
	"github.com/AbdullahZaher/ruxbase/tools/subscriptions"
)

func TestV0440TokenKeyChangedNotInRealtimeSync(t *testing.T) {
	app, err := tests.NewTestApp()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(app.Cleanup)

	user, err := app.FindAuthRecordByEmail("users", "test@example.com")
	if err != nil {
		t.Fatal(err)
	}

	user.RefreshTokenKey()
	if err := app.Save(user); err != nil {
		t.Fatal(err)
	}

	// The saving instance reports tokenKeyChanged:true.
	if got := user.PublicExport()[core.FieldNameTokenKeyChanged]; got != true {
		t.Fatalf("expected tokenKeyChanged=true on saved instance, got %v", got)
	}

	// Freshly loaded DB rows (used by realtime fan-out and delta sync) must never emit tokenKeyChanged.
	reloaded, err := app.FindRecordById("users", user.Id)
	if err != nil {
		t.Fatal(err)
	}
	if _, exists := reloaded.PublicExport()[core.FieldNameTokenKeyChanged]; exists {
		t.Fatalf("unexpected tokenKeyChanged key on reloaded DB record: %#v", reloaded.PublicExport())
	}
}

func TestV0440TokenKeyChangedConcurrentUnchangedSave(t *testing.T) {
	app, err := tests.NewTestApp()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(app.Cleanup)

	recA, err := app.FindAuthRecordByEmail("users", "test@example.com")
	if err != nil {
		t.Fatal(err)
	}
	recB, err := app.FindRecordById("users", recA.Id)
	if err != nil {
		t.Fatal(err)
	}

	// Concurrent credential change on recA rotates tokenKey in DB.
	recA.RefreshTokenKey()
	if err := app.Save(recA); err != nil {
		t.Fatal(err)
	}
	if got := recA.PublicExport()[core.FieldNameTokenKeyChanged]; got != true {
		t.Fatalf("expected tokenKeyChanged=true on recA, got %v", got)
	}

	// Unrelated non-credential update on recB must preserve the stored tokenKey and NOT emit tokenKeyChanged.
	recB.Set("name", "updated_without_cred_change")
	if err := app.Save(recB); err != nil {
		t.Fatal(err)
	}
	if _, exists := recB.PublicExport()[core.FieldNameTokenKeyChanged]; exists {
		t.Fatalf("unexpected tokenKeyChanged on unrelated concurrent save: %#v", recB.PublicExport())
	}
}

func TestV0440TokenKeyChangedHiddenOnOTPSaveFailure(t *testing.T) {
	app, err := tests.NewTestApp()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(app.Cleanup)

	usersCol, err := app.FindCollectionByNameOrId("users")
	if err != nil {
		t.Fatal(err)
	}
	usersCol.OTP.Enabled = true
	usersCol.MFA.Enabled = false
	if err := app.Save(usersCol); err != nil {
		t.Fatal(err)
	}

	user, err := app.FindAuthRecordByEmail(usersCol, "test@example.com")
	if err != nil {
		t.Fatal(err)
	}
	user.SetVerified(false)
	if err := app.Save(user); err != nil {
		t.Fatal(err)
	}

	otp := core.NewOTP(app)
	otp.SetCollectionRef(usersCol.Id)
	otp.SetRecordRef(user.Id)
	otp.SetSentTo(user.Email())
	otp.SetPassword("123456")
	if err := app.Save(otp); err != nil {
		t.Fatal(err)
	}

	// Force a non-ErrRecordChanged save failure during OTP verified-state upgrade.
	app.OnRecordValidate(usersCol.Name).BindFunc(func(e *core.RecordEvent) error {
		if e.Record.Id == user.Id && e.Record.Verified() {
			return errors.New("forced otp save failure")
		}
		return e.Next()
	})

	router, err := apis.NewRouter(app)
	if err != nil {
		t.Fatal(err)
	}
	mux, err := router.BuildMux()
	if err != nil {
		t.Fatal(err)
	}

	body, _ := json.Marshal(map[string]string{"otpId": otp.Id, "password": "123456"})
	req := httptest.NewRequest(http.MethodPost, "/api/collections/users/auth-with-otp", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
	}

	var resp struct {
		Record map[string]any `json:"record"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if _, exists := resp.Record[core.FieldNameTokenKeyChanged]; exists {
		t.Fatalf("tokenKeyChanged must be hidden when OTP save failed, got %#v", resp.Record)
	}
}

func TestV0440TokenKeyChangedErrRecordChangedOTP(t *testing.T) {
	app, err := tests.NewTestApp()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(app.Cleanup)

	usersCol, err := app.FindCollectionByNameOrId("users")
	if err != nil {
		t.Fatal(err)
	}
	usersCol.OTP.Enabled = true
	usersCol.MFA.Enabled = false
	if err := app.Save(usersCol); err != nil {
		t.Fatal(err)
	}

	user, err := app.FindAuthRecordByEmail(usersCol, "test@example.com")
	if err != nil {
		t.Fatal(err)
	}
	user.SetVerified(false)
	if err := app.Save(user); err != nil {
		t.Fatal(err)
	}
	origTokenKey := user.TokenKey()

	otp := core.NewOTP(app)
	otp.SetCollectionRef(usersCol.Id)
	otp.SetRecordRef(user.Id)
	otp.SetSentTo(user.Email())
	otp.SetPassword("123456")
	if err := app.Save(otp); err != nil {
		t.Fatal(err)
	}

	app.OnRecordValidate(usersCol.Name).BindFunc(func(e *core.RecordEvent) error {
		if e.Record.Id == user.Id && e.Record.Verified() {
			return core.ErrRecordChanged
		}
		return e.Next()
	})

	router, err := apis.NewRouter(app)
	if err != nil {
		t.Fatal(err)
	}
	mux, err := router.BuildMux()
	if err != nil {
		t.Fatal(err)
	}

	body, _ := json.Marshal(map[string]string{"otpId": otp.Id, "password": "123456"})
	req := httptest.NewRequest(http.MethodPost, "/api/collections/users/auth-with-otp", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)

	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 on ErrRecordChanged during OTP upgrade, got %d: %s", rec.Code, rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), core.FieldNameTokenKeyChanged) {
		t.Fatalf("unexpected tokenKeyChanged in error response: %s", rec.Body.String())
	}

	after, err := app.FindRecordById(usersCol, user.Id)
	if err != nil {
		t.Fatal(err)
	}
	if after.Verified() {
		t.Fatalf("expected user to remain unverified after ErrRecordChanged")
	}
	if after.TokenKey() != origTokenKey {
		t.Fatalf("expected tokenKey unchanged after ErrRecordChanged")
	}
}

func TestV0440OAuth2SecFetchSiteMatrixAndReset(t *testing.T) {
	app, err := tests.NewTestApp()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(app.Cleanup)

	router, err := apis.NewRouter(app)
	if err != nil {
		t.Fatal(err)
	}
	mux, err := router.BuildMux()
	if err != nil {
		t.Fatal(err)
	}

	client := subscriptions.NewDefaultClient()
	app.SubscriptionsBroker().Register(client)
	defer app.SubscriptionsBroker().Unregister(client.Id())

	cases := []struct {
		header string
		want   bool
	}{
		{"cross-site", true},
		{"none", true},
		{"same-origin", false},
		{"same-site", false},
		{"", false},
	}

	for _, tc := range cases {
		body := `{"clientId":"` + client.Id() + `","subscriptions":["@oauth2"]}`
		req := httptest.NewRequest(http.MethodPost, "/api/realtime", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		if tc.header != "" {
			req.Header.Set("Sec-Fetch-Site", tc.header)
		}
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)

		if rec.Code != http.StatusNoContent {
			t.Fatalf("sec-fetch-site=%q: expected 204, got %d: %s", tc.header, rec.Code, rec.Body.String())
		}
		got, _ := client.Get("@oauth2RequireConfirmation").(bool)
		if got != tc.want {
			t.Fatalf("sec-fetch-site=%q: expected @oauth2RequireConfirmation=%v, got %v", tc.header, tc.want, got)
		}
	}
}

func TestV0440OAuth2IdleTimerNotReset(t *testing.T) {
	app, err := tests.NewTestApp()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(app.Cleanup)

	var done = make(chan struct{})
	app.OnRealtimeConnectRequest().BindFunc(func(e *core.RealtimeConnectRequestEvent) error {
		e.IdleTimeout = 120 * time.Millisecond
		e.MaxTimeout = 2 * time.Second
		e.Client.Subscribe("@oauth2")
		go func() {
			for range 10 {
				time.Sleep(45 * time.Millisecond)
				e.Client.Send(subscriptions.Message{Name: "ping", Data: []byte(`{}`)})
			}
			close(done)
		}()
		return e.Next()
	})

	router, err := apis.NewRouter(app)
	if err != nil {
		t.Fatal(err)
	}
	mux, err := router.BuildMux()
	if err != nil {
		t.Fatal(err)
	}

	req := httptest.NewRequest(http.MethodGet, "/api/realtime", nil)
	rec := httptest.NewRecorder()
	start := time.Now()
	mux.ServeHTTP(rec, req)
	elapsed := time.Since(start)
	<-done

	if elapsed >= 380*time.Millisecond {
		t.Fatalf("expected @oauth2 SSE stream to expire near IdleTimeout (120ms) despite messages, lasted %v", elapsed)
	}
}

func TestV0440OAuth2NonLatinSlugifyFallback(t *testing.T) {
	if got := inflector.Slugify("عبدالله زاهر", ""); got != "" {
		t.Fatalf("expected empty slug for Arabic display name (safe autogen fallback), got %q", got)
	}
	if got := inflector.Slugify("John Doe", ""); got != "johndoe" {
		t.Fatalf("expected johndoe, got %q", got)
	}
}
