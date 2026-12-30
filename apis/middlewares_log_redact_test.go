package apis_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/AbdullahZaher/ruxbase/apis"
	"github.com/AbdullahZaher/ruxbase/core"
	"github.com/AbdullahZaher/ruxbase/tests"
)

func TestActivityLogRedactsCredentialsInURLs(t *testing.T) {
	app, err := tests.NewTestApp()
	if err != nil {
		t.Fatal(err)
	}
	defer app.Cleanup()

	app.Settings().Logs.MaxDays = 1
	app.Settings().Logs.MinLevel = 0

	router, err := apis.NewRouter(app)
	if err != nil {
		t.Fatal(err)
	}
	mux, err := router.BuildMux()
	if err != nil {
		t.Fatal(err)
	}

	logged := make(chan map[string]any, 10)
	app.OnModelCreate(core.LogsTableName).BindFunc(func(e *core.ModelEvent) error {
		if log, ok := e.Model.(*core.Log); ok && log.Data["type"] == "request" {
			logged <- log.Data
		}
		return e.Next()
	})

	req := httptest.NewRequest(http.MethodGet,
		"/api/missing?thumb=10x10&token=secret1&Access_Token=secret2&%74oken=secret3&a=1;refresh_token=secret4", nil)
	req.Header.Set("Referer", "https://example.com/p?token=secret5&page=2#access_token=secret6")
	mux.ServeHTTP(httptest.NewRecorder(), req)

	req = httptest.NewRequest(http.MethodGet, "/api/oauth2-redirect?state=x&code=secret7", nil)
	req.Header.Set("Referer", "https://example.com/%zz?token=secret8")
	mux.ServeHTTP(httptest.NewRecorder(), req)

	// flush the batched logs
	if err := app.Logger().Handler().(interface {
		WriteAll(ctx context.Context) error
	}).WriteAll(context.Background()); err != nil {
		t.Fatal(err)
	}

	found := make(map[string]bool, 2)
	for range 2 {
		select {
		case data := <-logged:
			url, _ := data["url"].(string)
			referer, _ := data["referer"].(string)
			if !strings.HasPrefix(referer, "https://example.com/") {
				t.Errorf("expected the referer address to be kept, got %q", referer)
			}
			if strings.Contains(url+referer, "secret") {
				t.Errorf("credential stored in url %q or referer %q", url, referer)
			}
			matched := false
			for _, wanted := range []string{"thumb=10x10", "state=x"} {
				if strings.Contains(url, wanted) {
					if found[wanted] {
						t.Errorf("duplicate request log for %q: %q", wanted, url)
					}
					found[wanted] = true
					matched = true
				}
			}
			if !matched {
				t.Errorf("unexpected request log url %q", url)
			}
		case <-time.After(5 * time.Second):
			t.Fatal("no request log")
		}
	}
	for _, wanted := range []string{"thumb=10x10", "state=x"} {
		if !found[wanted] {
			t.Errorf("missing request log containing %q", wanted)
		}
	}
}
