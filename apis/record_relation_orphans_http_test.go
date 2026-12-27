package apis_test

import (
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

// ruxbase: a request that references a record while it is being deleted must be
// rejected and must not be answered with success.
func TestRequestReferencesRecordDuringDelete(t *testing.T) {
	scenarios := []struct{ name, method, url, body string }{
		{"create", http.MethodPost, "/api/collections/orphan_children/records", `{"rel":"%[1]s"}`},
		{"update", http.MethodPatch, "/api/collections/orphan_children/records/%[2]s", `{"rel":"%[1]s"}`},
		{"batch create", http.MethodPost, "/api/batch", `{"requests":[{"method":"POST","url":"/api/collections/orphan_children/records","body":{"rel":"%[1]s"}}]}`},
		{"batch update", http.MethodPost, "/api/batch", `{"requests":[{"method":"PATCH","url":"/api/collections/orphan_children/records/%[2]s","body":{"rel":"%[1]s"}}]}`},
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
			children.CreateRule, children.UpdateRule = types.Pointer(""), types.Pointer("")
			children.Fields.Add(&core.RelationField{Name: "rel", CollectionId: parents.Id, CascadeDelete: true, MaxSelect: 1})
			check(app.Save(children))
			parent := core.NewRecord(parents)
			check(app.Save(parent))
			child := core.NewRecord(children)
			check(app.Save(child))

			validated := make(chan struct{}, 1)
			signal := func(e *core.RecordEvent) error {
				select {
				case validated <- struct{}{}:
				default:
				}
				return e.Next()
			}
			app.OnRecordCreateExecute(children.Name).BindFunc(signal)
			app.OnRecordUpdateExecute(children.Name).BindFunc(signal)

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
					url := s.url
					if strings.Contains(url, "%") {
						url = strings.ReplaceAll(url, "%[2]s", child.Id)
					}
					// both arguments are used by explicit index, the first one always
					body := strings.NewReplacer("%[1]s", parent.Id, "%[2]s", child.Id).Replace(s.body)
					req := httptest.NewRequest(s.method, url, strings.NewReader(body))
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
				time.Sleep(300 * time.Millisecond) // let an unprotected write finish
				return nil
			}))

			var rec *httptest.ResponseRecorder
			select {
			case rec = <-done:
			case <-time.After(30 * time.Second):
				t.Fatal("the request didn't finish")
			}
			if rec.Code != http.StatusBadRequest {
				t.Errorf("expected 400, got %d %s", rec.Code, rec.Body)
			}
			records, err := app.FindAllRecords(children)
			check(err)
			for _, r := range records {
				if r.GetString("rel") == parent.Id {
					t.Errorf("ORPHAN: %s references the deleted record", r.Id)
				}
			}
			t.Logf("%d %s", rec.Code, rec.Body)
		})
	}
}
