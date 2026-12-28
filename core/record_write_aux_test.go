package core_test

// ruxbase: the save of a record through the app of an auxiliary transaction
// ends with the main database: it is committed unless that transaction is
// inside a main one.

import (
	"errors"
	"testing"

	"github.com/AbdullahZaher/ruxbase/core"
)

func (f *patchFixture) exists(record *core.Record, name string) bool {
	f.t.Helper()
	fsys, err := f.app.NewFilesystem()
	if err != nil {
		f.t.Fatal(err)
	}
	defer func() { _ = fsys.Close() }()
	ok, err := fsys.Exists(record.BaseFilesPath() + "/" + name)
	if err != nil {
		f.t.Fatal(err)
	}
	return ok
}

// the hooks of the outcome of the record writes
func (f *patchFixture) outcomes() map[string]int {
	seen := map[string]int{}
	count := func(name string) func(e *core.ModelEvent) error {
		return func(e *core.ModelEvent) error {
			if e.Model.TableName() == f.collection.Name {
				seen[name]++
			}
			return e.Next()
		}
	}
	failed := func(name string) func(e *core.ModelErrorEvent) error {
		return func(e *core.ModelErrorEvent) error {
			if e.Model.TableName() == f.collection.Name {
				seen[name]++
			}
			return e.Next()
		}
	}
	f.app.OnModelAfterCreateSuccess().BindFunc(count("created"))
	f.app.OnModelAfterUpdateSuccess().BindFunc(count("updated"))
	f.app.OnModelAfterDeleteSuccess().BindFunc(count("deleted"))
	f.app.OnModelAfterCreateError().BindFunc(failed("create failed"))
	f.app.OnModelAfterUpdateError().BindFunc(failed("update failed"))
	f.app.OnModelAfterDeleteError().BindFunc(failed("delete failed"))
	return seen
}

func abortAux(t *testing.T, app core.App, save func(tx core.App) error) {
	t.Helper()
	err := app.AuxRunInTransaction(func(tx core.App) error {
		if err := save(tx); err != nil {
			t.Fatal(err)
		}
		return errAbort
	})
	if !errors.Is(err, errAbort) {
		t.Fatal(err)
	}
}

func TestRecordFilesAfterRolledBackAuxTransaction(t *testing.T) {
	for name, load := range map[string]func(f *patchFixture) *core.Record{
		"request record": func(f *patchFixture) *core.Record {
			r := f.find()
			core.ArmRecordWrite(r)
			return r
		},
		"loaded record": (*patchFixture).find,
	} {
		t.Run(name, func(t *testing.T) {
			f := newPatchFixture(t)
			record := load(f)
			record.Set("doc", patchFile(t, "mine"))
			seen := f.outcomes()

			abortAux(t, f.app, func(tx core.App) error { return tx.Save(record) })

			stored := f.find().GetString("doc")
			if stored == "" || !f.exists(record, stored) {
				t.Fatalf("expected the committed file %q to stay", stored)
			}
			if seen["updated"] != 1 || seen["update failed"] != 0 {
				t.Fatalf("expected the success hooks, got %v", seen)
			}
		})
	}
}

func TestRecordHooksOfRolledBackAuxTransaction(t *testing.T) {
	f := newPatchFixture(t)
	record := core.NewRecord(f.collection)
	record.Set("doc", patchFile(t, "created"))
	seen := f.outcomes()

	abortAux(t, f.app, func(tx core.App) error { return tx.Save(record) })
	stored, err := f.app.FindRecordById(f.collection, record.Id)
	if err != nil || !f.exists(record, stored.GetString("doc")) || record.IsNew() {
		t.Fatalf("expected the created record and its file, got %v", err)
	}

	abortAux(t, f.app, func(tx core.App) error { return tx.Delete(stored) })

	if seen["created"] != 1 || seen["deleted"] != 1 || len(seen) != 2 {
		t.Fatalf("expected only the success hooks, got %v", seen)
	}
}

// inside a main transaction its outcome decides
func TestRecordFilesOfAuxTransactionInMain(t *testing.T) {
	f := newPatchFixture(t)
	record := f.find()
	core.ArmRecordWrite(record)
	record.Set("doc", patchFile(t, "mine"))
	seen := f.outcomes()

	err := f.app.RunInTransaction(func(tx core.App) error {
		abortAux(t, tx, func(aux core.App) error { return aux.Save(record) })
		if len(seen) != 0 {
			t.Errorf("expected no outcome before the commit, got %v", seen)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}

	stored := f.find().GetString("doc")
	if stored == "" || !f.exists(record, stored) || seen["updated"] != 1 || seen["update failed"] != 0 {
		t.Fatalf("expected the committed file %q and the success hooks, got %v", stored, seen)
	}
}
