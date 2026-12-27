package core_test

import (
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/AbdullahZaher/ruxbase/core"
	"github.com/AbdullahZaher/ruxbase/tests"
	"github.com/AbdullahZaher/ruxbase/tools/types"
)

type lockFixture struct {
	t               *testing.T
	app             *tests.TestApp
	invoices, lines *core.Collection
	tenantId        string
}

// newLockFixture creates tenant scoped invoices with unique (tenant_id, number) and their lines.
func newLockFixture(t *testing.T) *lockFixture {
	t.Helper()

	app, err := tests.NewTestApp()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(app.Cleanup)

	tenant, err := app.CreateTenant("Locks", "locks")
	if err != nil {
		t.Fatal(err)
	}
	f := &lockFixture{t: t, app: app, tenantId: tenant.Id}

	f.invoices = core.NewBaseCollection("lock_invoices")
	f.invoices.TenantScoped = true
	f.invoices.ListRule = types.Pointer("")
	f.invoices.Fields.Add(
		&core.TextField{Name: core.TenantIdField},
		&core.TextField{Name: "number"},
		&core.NumberField{Name: "total"},
	)
	f.invoices.AddIndex("lock_invoices_number", true, "tenant_id, number", "")
	f.save(f.invoices)

	f.invoices.Fields.Add(&core.RelationField{Name: "related", CollectionId: f.invoices.Id, MaxSelect: 1})
	f.save(f.invoices)

	f.lines = core.NewBaseCollection("lock_lines")
	f.lines.Fields.Add(&core.RelationField{Name: "invoice", CollectionId: f.invoices.Id, MaxSelect: 1})
	f.save(f.lines)

	return f
}

func (f *lockFixture) save(model core.Model) {
	f.t.Helper()
	if err := f.app.Save(model); err != nil {
		f.t.Fatal(err)
	}
}

func (f *lockFixture) newInvoice(number string) *core.Record {
	f.t.Helper()
	r := core.NewRecord(f.invoices)
	r.Set(core.TenantIdField, f.tenantId)
	r.Set("number", number)
	f.save(r)
	return r
}

func (f *lockFixture) find(id string) *core.Record {
	f.t.Helper()
	r, err := f.app.FindRecordById(f.invoices, id)
	if err != nil {
		f.t.Fatal(err)
	}
	return r
}

// parallel runs the operations in tenant guard transactions and fails instead of hanging.
func (f *lockFixture) parallel(n int, op func(i int, txApp core.App) error) {
	f.t.Helper()

	results := make(chan error, n)
	for i := range n {
		go func() {
			results <- core.RunWithTenantWriteGuard(f.app, f.tenantId, func(txApp core.App) error {
				return op(i, txApp)
			})
		}()
	}

	for range n {
		select {
		case err := <-results:
			if err != nil {
				f.t.Error(err)
			}
		case <-time.After(relConcTimeout):
			// release the stuck sessions so that the cleanup doesn't hang
			_, _ = f.app.DB().NewQuery("SELECT pg_terminate_backend(pid) FROM pg_stat_activity WHERE datname = current_database() AND pid <> pg_backend_pid()").Execute()
			f.t.Fatal("the writes didn't finish")
		}
	}
}

func TestRecordLockHookUpdatesReferencedRecord(t *testing.T) {
	for _, scenario := range []struct {
		name      string
		writes    int
		globalApp bool
	}{
		{"event app", 4, false},
		{"global app", 1, true},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			f := newLockFixture(t)
			invoice := f.newInvoice("1")

			// wait until all lines are inserted and hold their lock on the invoice
			var inserted sync.WaitGroup
			inserted.Add(scenario.writes)

			f.app.OnRecordCreate(f.lines.Name).BindFunc(func(e *core.RecordEvent) error {
				if err := e.Next(); err != nil {
					return err
				}
				inserted.Done()
				inserted.Wait()

				app := e.App
				if scenario.globalApp {
					app = f.app
				}
				parent, err := app.FindRecordById(f.invoices, e.Record.GetString("invoice"))
				if err != nil {
					return err
				}
				parent.Set("total+", 1)
				return app.Save(parent)
			})

			f.parallel(scenario.writes, func(_ int, txApp core.App) error {
				line := core.NewRecord(f.lines)
				line.Set("invoice", invoice.Id)
				return txApp.Save(line)
			})
		})
	}
}

func TestRecordLockMutualUpdates(t *testing.T) {
	f := newLockFixture(t)

	for i := range 15 {
		pair := []*core.Record{f.newInvoice(fmt.Sprint(i, "a")), f.newInvoice(fmt.Sprint(i, "b"))}

		f.parallel(2, func(j int, txApp core.App) error {
			record, err := txApp.FindRecordById(f.invoices, pair[j].Id)
			if err != nil {
				return err
			}
			record.Set("related", pair[1-j].Id)
			return txApp.Save(record)
		})
	}
}

func TestRecordTenantUpdateWritesAllValues(t *testing.T) {
	f := newLockFixture(t)
	id := f.newInvoice("1").Id

	// a changed unique value
	changed := f.find(id)
	changed.Set("number", "2")
	f.save(changed)
	if v := f.find(id).GetString("number"); v != "2" {
		t.Fatalf("expected the changed number, got %q", v)
	}

	// a stale instance writes its unchanged unique value back
	stale := f.find(id)
	other := f.find(id)
	other.Set("number", "3")
	f.save(other)
	stale.Set("total", 5)
	f.save(stale)
	if v := f.find(id).GetString("number"); v != "2" {
		t.Fatalf("expected the number of the saved instance, got %q", v)
	}

	// a record that was never loaded
	manual := core.NewRecord(f.invoices)
	manual.Id = id
	manual.MarkAsNotNew()
	manual.Set(core.TenantIdField, f.tenantId)
	manual.Set("number", "4")
	f.save(manual)
	if r := f.find(id); r.GetString("number") != "4" || r.GetFloat("total") != 0 {
		t.Fatalf("expected all values to be written, got %v", r.FieldsData())
	}
}

// The unchanged unique values of all column types are recognized, so the update
// doesn't block a new reference.
func TestRecordTenantUpdateDoesNotBlockReferences(t *testing.T) {
	f := newLockFixture(t)

	f.invoices.Fields.Add(
		&core.BoolField{Name: "paid"},
		&core.DateField{Name: "due"},
		&core.JSONField{Name: "meta"},
		&core.GeoPointField{Name: "place"},
		&core.SelectField{Name: "tags", Values: []string{"a", "b"}, MaxSelect: 2},
		&core.TextField{Name: "title"},
	)
	columns := []string{"total", "paid", "due", "meta", "place", "tags", "related"}
	for _, column := range columns {
		f.invoices.AddIndex("lock_invoices_"+column, true, column, "")
	}
	f.save(f.invoices)

	// the unique columns need distinct values in the two records
	related := f.newInvoice("2").Id
	invoice := core.NewRecord(f.invoices)
	invoice.Set(core.TenantIdField, f.tenantId)
	invoice.Set("number", "1")
	invoice.Set("total", 1.5)
	invoice.Set("paid", true)
	invoice.Set("due", "2026-01-02 03:04:05.678Z")
	invoice.Set("meta", map[string]any{"b": 1, "a": []int{2}})
	invoice.Set("place", types.GeoPoint{Lon: 1.25, Lat: 2.5})
	invoice.Set("tags", []string{"b", "a"})
	invoice.Set("related", related)
	f.save(invoice)
	invoice = f.find(invoice.Id)

	err := f.app.RunInTransaction(func(txApp core.App) error {
		invoice.Set("title", "updated")
		if err := txApp.Save(invoice); err != nil {
			return err
		}
		done := make(chan error, 1)
		go func() {
			line := core.NewRecord(f.lines)
			line.Set("invoice", invoice.Id)
			done <- f.app.Save(line)
		}()
		select {
		case err := <-done:
			return err
		case <-time.After(5 * time.Second):
			defer func() { go func() { <-done }() }()
			return errors.New("the new reference is blocked by the update")
		}
	})
	if err != nil {
		t.Fatal(err)
	}
}
