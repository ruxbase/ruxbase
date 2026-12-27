package apis_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/AbdullahZaher/ruxbase/apis"
	"github.com/AbdullahZaher/ruxbase/core"
	"github.com/AbdullahZaher/ruxbase/tests"
	"github.com/AbdullahZaher/ruxbase/tools/types"
)

// ruxbase: the shape of the responses of a rejected commit
func TestRejectedReferenceResponses(t *testing.T) {
	scenarios := []struct{ name, url, body, errorPath string }{
		{
			"batch",
			"/api/batch",
			`{"requests":[{"method":"POST","url":"/api/collections/orphan_children/records","body":{}},` +
				`{"method":"POST","url":"/api/collections/orphan_children/records","body":{"rel":"%s"}}]}`,
			"data.requests.1.response.data.rel.code",
		},
		{
			"sync",
			"/api/realtime/sync",
			`{"collection":"orphan_children","mutations":[{"action":"create","id":"abcdefgh1234567","data":{"rel":"%s"}}]}`,
			"data.rel.code",
		},
	}

	for _, s := range scenarios {
		t.Run(s.name, func(t *testing.T) {
			app, err := tests.NewTestApp()
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(app.Cleanup)
			check := func(err error) {
				t.Helper()
				if err != nil {
					t.Fatal(err)
				}
			}

			app.Settings().Batch.Enabled = true
			app.Settings().Batch.MaxRequests = 5
			app.Settings().Batch.Timeout = 30

			parents := core.NewBaseCollection("orphan_parents")
			check(app.Save(parents))
			children := core.NewBaseCollection("orphan_children")
			children.ListRule, children.CreateRule = types.Pointer(""), types.Pointer("")
			children.Fields.Add(&core.RelationField{Name: "rel", CollectionId: parents.Id, MaxSelect: 1})
			check(app.Save(children))
			parent := core.NewRecord(parents)
			check(app.Save(parent))

			validated := make(chan struct{}, 1)
			app.OnRecordCreateExecute(children.Name).BindFunc(func(e *core.RecordEvent) error {
				if e.Record.GetString("rel") != "" {
					select {
					case validated <- struct{}{}:
					default:
					}
				}
				return e.Next()
			})

			router, err := apis.NewRouter(app)
			check(err)
			mux, err := router.BuildMux()
			check(err)

			done := make(chan *httptest.ResponseRecorder, 1)
			check(app.RunInTransaction(func(txApp core.App) error {
				if err := txApp.Delete(parent); err != nil {
					return err
				}
				go func() {
					req := httptest.NewRequest(http.MethodPost, s.url, strings.NewReader(fmt.Sprintf(s.body, parent.Id)))
					req.Header.Set("Content-Type", "application/json")
					rec := httptest.NewRecorder()
					mux.ServeHTTP(rec, req)
					done <- rec
				}()
				select {
				case <-validated:
				case <-time.After(10 * time.Second):
					return fmt.Errorf("the request didn't reach its write")
				}
				time.Sleep(300 * time.Millisecond)
				return nil
			}))

			var rec *httptest.ResponseRecorder
			select {
			case rec = <-done:
			case <-time.After(30 * time.Second):
				t.Fatal("the request didn't finish")
			}
			if rec.Code != http.StatusBadRequest {
				t.Fatalf("expected 400, got %d %s", rec.Code, rec.Body)
			}

			var body any
			check(json.Unmarshal(rec.Body.Bytes(), &body))
			for _, key := range strings.Split(s.errorPath, ".") {
				object, _ := body.(map[string]any)
				body = object[key]
			}
			if body != "validation_missing_rel_records" {
				t.Fatalf("expected the missing relation error at %s, got %s", s.errorPath, rec.Body)
			}
			if total, err := app.CountRecords(children); err != nil || total != 0 {
				t.Fatalf("expected no stored records, got %d (%v)", total, err)
			}
		})
	}
}
