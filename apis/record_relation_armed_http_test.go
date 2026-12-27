package apis_test

import (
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

// ruxbase: an update that doesn't change a relation succeeds while the related
// record is being deleted, and keeps what the delete did to the relation
func TestUpdateOtherFieldDuringRelatedDelete(t *testing.T) {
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

	parents := core.NewBaseCollection("armed_parents")
	check(app.Save(parents))
	children := core.NewBaseCollection("armed_children")
	children.UpdateRule = types.Pointer("")
	children.Fields.Add(
		&core.TextField{Name: "title"},
		&core.RelationField{Name: "rel", CollectionId: parents.Id, MaxSelect: 1},
	)
	check(app.Save(children))
	parent := core.NewRecord(parents)
	check(app.Save(parent))
	child := core.NewRecord(children)
	child.Set("rel", parent.Id)
	check(app.Save(child))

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
			url := "/api/collections/armed_children/records/" + child.Id
			req := httptest.NewRequest(http.MethodPatch, url, strings.NewReader(`{"title":"new"}`))
			req.Header.Set("Content-Type", "application/json")
			rec := httptest.NewRecorder()
			mux.ServeHTTP(rec, req)
			done <- rec
		}()
		time.Sleep(500 * time.Millisecond) // let the request reach the row lock
		return nil
	}))

	select {
	case rec := <-done:
		if rec.Code != http.StatusOK {
			t.Fatalf("expected 200, got %d %s", rec.Code, rec.Body)
		}
	case <-time.After(30 * time.Second):
		t.Fatal("the request didn't finish")
	}
	stored, err := app.FindRecordById(children, child.Id)
	check(err)
	if stored.GetString("title") != "new" || stored.GetString("rel") != "" {
		t.Fatalf("unexpected child %v", stored.FieldsData())
	}
}
