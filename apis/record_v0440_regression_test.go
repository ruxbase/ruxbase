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

func TestV0440TokenKeyChangedConcurrentDBConflictOTP(t *testing.T) {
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

	var concurrentTokenKey string
	var concurrentErr error
	// Perform an actual concurrent DB commit between record load/arming and OTP's Save.
	app.OnRecordAuthWithOTPRequest(usersCol.Name).BindFunc(func(e *core.RecordAuthWithOTPRequestEvent) error {
		other, err := e.App.FindRecordById(usersCol, user.Id)
		if err != nil {
			concurrentErr = err
			return err
		}
		other.SetEmail("concurrent_otp_conflict@example.com")
		other.RefreshTokenKey()
		if err := e.App.Save(other); err != nil {
			concurrentErr = err
			return err
		}
		concurrentTokenKey = other.TokenKey()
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

	if concurrentErr != nil {
		t.Fatalf("concurrent DB write failed: %v", concurrentErr)
	}
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 on concurrent DB conflict during OTP upgrade, got %d: %s", rec.Code, rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), core.FieldNameTokenKeyChanged) {
		t.Fatalf("unexpected tokenKeyChanged in conflict response: %s", rec.Body.String())
	}

	after, err := app.FindRecordById(usersCol, user.Id)
	if err != nil {
		t.Fatal(err)
	}
	if after.Verified() {
		t.Fatalf("expected user to remain unverified after concurrent DB email change")
	}
	if after.Email() != "concurrent_otp_conflict@example.com" {
		t.Fatalf("expected concurrent email to be preserved, got %q", after.Email())
	}
	if after.TokenKey() != concurrentTokenKey {
		t.Fatalf("expected concurrent tokenKey to be preserved")
	}
}

func TestV0440TokenKeyChangedNotInRealtimeSyncHTTP(t *testing.T) {
	app, err := tests.NewTestApp()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(app.Cleanup)

	su, err := app.FindAuthRecordByEmail(core.CollectionNameSuperusers, "test@example.com")
	if err != nil {
		t.Fatal(err)
	}
	suToken, err := su.NewAuthToken()
	if err != nil {
		t.Fatal(err)
	}

	user, err := app.FindAuthRecordByEmail("users", "test@example.com")
	if err != nil {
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

	// Capture an initial sync timestamp via the real HTTP endpoint.
	initReq := httptest.NewRequest(http.MethodGet, "/api/realtime/sync?collection=users", nil)
	initReq.Header.Set("Authorization", suToken)
	initRec := httptest.NewRecorder()
	mux.ServeHTTP(initRec, initReq)
	if initRec.Code != http.StatusOK {
		t.Fatalf("initial /api/realtime/sync failed: %d: %s", initRec.Code, initRec.Body.String())
	}
	var initResp struct {
		SyncedAt string           `json:"syncedAt"`
		Records  []map[string]any `json:"records"`
	}
	if err := json.Unmarshal(initRec.Body.Bytes(), &initResp); err != nil {
		t.Fatal(err)
	}

	// Rotate the user's tokenKey via save (simulating credential change).
	user.RefreshTokenKey()
	if err := app.Save(user); err != nil {
		t.Fatal(err)
	}
	if got := user.PublicExport()[core.FieldNameTokenKeyChanged]; got != true {
		t.Fatalf("expected tokenKeyChanged=true on saved instance, got %v", got)
	}

	// Query the real delta sync HTTP endpoint with since=<initResp.SyncedAt>.
	deltaReq := httptest.NewRequest(http.MethodGet, "/api/realtime/sync?collection=users&since="+initResp.SyncedAt, nil)
	deltaReq.Header.Set("Authorization", suToken)
	deltaRec := httptest.NewRecorder()
	mux.ServeHTTP(deltaRec, deltaReq)
	if deltaRec.Code != http.StatusOK {
		t.Fatalf("delta /api/realtime/sync failed: %d: %s", deltaRec.Code, deltaRec.Body.String())
	}
	var deltaResp struct {
		Records []map[string]any `json:"records"`
	}
	if err := json.Unmarshal(deltaRec.Body.Bytes(), &deltaResp); err != nil {
		t.Fatal(err)
	}

	var found bool
	for _, r := range deltaResp.Records {
		if r["id"] == user.Id {
			found = true
		}
		if _, exists := r[core.FieldNameTokenKeyChanged]; exists {
			t.Fatalf("unexpected tokenKeyChanged in HTTP delta sync record: %#v", r)
		}
		if _, exists := r[core.FieldNameTokenKey]; exists {
			t.Fatalf("unexpected tokenKey in HTTP delta sync record: %#v", r)
		}
		if _, exists := r[core.FieldNamePassword]; exists {
			t.Fatalf("unexpected password in HTTP delta sync record: %#v", r)
		}
	}
	if !found {
		t.Fatalf("expected updated user %q in HTTP delta sync response, got %d records", user.Id, len(deltaResp.Records))
	}
}

func TestV0440ForwardedRealtimeSecFetchSite(t *testing.T) {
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
		headers := make(http.Header)
		headers.Set("Content-Type", "application/json")
		if tc.header != "" {
			headers.Set("Sec-Fetch-Site", tc.header)
		}

		body := `{"clientId":"` + client.Id() + `","subscriptions":["@oauth2"]}`
		status, _, respBody, err := apis.ExecuteForwardedRequestForTest(
			http.MethodPost,
			"/api/realtime",
			headers,
			[]byte(body),
			"203.0.113.10:12345",
			int64((5 * time.Second).Milliseconds()),
			mux,
		)
		if err != nil {
			t.Fatalf("sec-fetch-site=%q: forwarded request failed: %v", tc.header, err)
		}
		if status != http.StatusNoContent {
			t.Fatalf("sec-fetch-site=%q: expected 204, got %d: %s", tc.header, status, string(respBody))
		}

		got, _ := client.Get("@oauth2RequireConfirmation").(bool)
		if got != tc.want {
			t.Fatalf("sec-fetch-site=%q: expected @oauth2RequireConfirmation=%v, got %v", tc.header, tc.want, got)
		}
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
