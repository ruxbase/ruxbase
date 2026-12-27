package apis_test

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/AbdullahZaher/ruxbase/apis"
	"github.com/AbdullahZaher/ruxbase/core"
	"github.com/AbdullahZaher/ruxbase/tests"
	"github.com/AbdullahZaher/ruxbase/tools/types"
)

// Batches that add a line and patch its invoice must not deadlock each other.
func TestBatchAddReferenceAndUpdateReferencedRecord(t *testing.T) {
	const parallel = 4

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
	app.Settings().Batch.MaxRequests = 10
	app.Settings().Batch.Timeout = 30

	tenant, err := app.CreateTenant("Locks", "locks")
	check(err)
	users, err := app.FindCollectionByNameOrId("users")
	check(err)
	user := core.NewRecord(users)
	user.SetEmail("locks@example.com")
	user.SetRandomPassword()
	check(app.Save(user))
	_, err = app.AddTenantMember(tenant.Id, user.Id, core.RoleMember)
	check(err)
	token, err := user.NewAuthToken()
	check(err)

	newCollection := func(name string) *core.Collection {
		c := core.NewBaseCollection(name)
		c.TenantScoped = true
		c.ListRule, c.ViewRule = types.Pointer(""), types.Pointer("")
		c.CreateRule, c.UpdateRule = types.Pointer(""), types.Pointer("")
		c.Fields.Add(&core.TextField{Name: core.TenantIdField})
		return c
	}
	invoices := newCollection("lock_invoices")
	invoices.Fields.Add(&core.TextField{Name: "number"}, &core.NumberField{Name: "total"})
	invoices.AddIndex("lock_invoices_number", true, "tenant_id, number", "")
	check(app.Save(invoices))
	lines := newCollection("lock_lines")
	lines.Fields.Add(&core.RelationField{Name: "invoice", CollectionId: invoices.Id, MaxSelect: 1})
	check(app.Save(lines))

	invoice := core.NewRecord(invoices)
	invoice.Set(core.TenantIdField, tenant.Id)
	invoice.Set("number", "1")
	check(app.Save(invoice))

	// wait until all lines are inserted and hold their lock on the invoice
	var inserted sync.WaitGroup
	inserted.Add(parallel)
	app.OnRecordCreate(lines.Name).BindFunc(func(e *core.RecordEvent) error {
		if err := e.Next(); err != nil {
			return err
		}
		inserted.Done()
		inserted.Wait()
		return nil
	})

	router, err := apis.NewRouter(app)
	check(err)
	mux, err := router.BuildMux()
	check(err)

	headers := map[string]string{"X-Tenant-Id": tenant.Id}
	body, err := json.Marshal(map[string]any{"requests": []any{
		map[string]any{"method": "POST", "url": "/api/collections/lock_lines/records", "headers": headers, "body": map[string]any{"invoice": invoice.Id}},
		map[string]any{"method": "PATCH", "url": "/api/collections/lock_invoices/records/" + invoice.Id, "headers": headers, "body": map[string]any{"total+": 1}},
	}})
	check(err)

	responses := make(chan *httptest.ResponseRecorder, parallel)
	for range parallel {
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			req := httptest.NewRequest(http.MethodPost, "/api/batch", bytes.NewReader(body)).WithContext(ctx)
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("Authorization", token)
			req.Header.Set("X-Tenant-Id", tenant.Id)
			rec := httptest.NewRecorder()
			mux.ServeHTTP(rec, req)
			responses <- rec
		}()
	}

	for range parallel {
		select {
		case rec := <-responses:
			if rec.Code != http.StatusOK {
				t.Errorf("expected 200, got %d %s", rec.Code, rec.Body)
			}
		case <-time.After(time.Minute):
			t.Fatal("the requests didn't finish")
		}
	}
}
