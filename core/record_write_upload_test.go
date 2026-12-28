package core_test

// ruxbase: an uploaded file is removed only when no save of the instance or of
// its copies can have stored its name

import (
	"testing"

	"github.com/AbdullahZaher/ruxbase/core"
)

// filesExist checks that every file that the row names exists.
func (f *patchFixture) filesExist() {
	f.t.Helper()
	record := f.find()
	for _, name := range append(record.GetStringSlice("files"), record.GetStringSlice("doc")...) {
		if name != "" && !f.exists(record, name) {
			f.t.Errorf("the row names the missing file %s", name)
		}
	}
}

func (f *patchFixture) rejectLargeN() {
	f.t.Helper()
	_, err := f.app.DB().NewQuery("ALTER TABLE patched ADD CONSTRAINT patched_small CHECK (n < 50)").Execute()
	f.must(err)
}

var uploadRecords = map[string]func(r *core.Record){
	"request": core.ArmRecordWrite,
	"custom":  func(*core.Record) {},
}

func TestRecordUploadOfACopyIsKept(t *testing.T) {
	for kind, prepare := range uploadRecords {
		t.Run(kind+"/rolled back", func(t *testing.T) {
			f := newPatchFixture(t)
			r := f.find()
			prepare(r)
			r.Set("doc", patchFile(t, "mine"))
			f.save(f.app, r.Clone())
			f.rolledBack(false, func(app core.App) { f.save(app, r) })
			f.filesExist()
			f.sameFiles(1)
		})
		t.Run(kind+"/failed", func(t *testing.T) {
			f := newPatchFixture(t)
			f.rejectLargeN()
			r := f.find()
			prepare(r)
			r.Set("doc", patchFile(t, "mine"))
			f.save(f.app, r.Clone())
			r.Set("n", 77)
			if f.app.Save(r) == nil {
				t.Fatal("expected an error")
			}
			f.filesExist()
			f.sameFiles(1)
		})
	}
}

func TestRecordUploadStoredBeforeASavepoint(t *testing.T) {
	for kind, prepare := range uploadRecords {
		for name, change := range map[string]bool{"unchanged": false, "changed": true} {
			t.Run(kind+"/"+name, func(t *testing.T) {
				f := newPatchFixture(t)
				r := f.find()
				prepare(r)
				r.Set("doc", patchFile(t, "mine"))
				f.must(f.app.RunInTransaction(func(tx core.App) error {
					f.save(tx, r)
					_ = tx.RunInTransaction(func(sp core.App) error {
						if change {
							r.Set("title", "x")
						}
						f.save(sp, r)
						return errAbort
					})
					return nil
				}))
				f.filesExist()
				f.sameFiles(1)
			})
		}
	}
}

func TestRecordUploadOfARolledBackSaveIsStoredAgain(t *testing.T) {
	for kind, prepare := range uploadRecords {
		t.Run(kind, func(t *testing.T) {
			f := newPatchFixture(t)
			r := f.find()
			prepare(r)
			r.Set("doc", patchFile(t, "mine"))
			f.rolledBack(false, func(app core.App) { f.save(app, r) })
			f.sameFiles(0)
			// refused as a new name, unless the save isn't validated
			if f.app.Save(r) == nil {
				t.Fatal("expected a validation error")
			}
			f.sameFiles(0)
			f.must(f.app.SaveNoValidate(r))
			f.filesExist()
			f.sameFiles(1)
		})
	}
}

// the replaced file is named by the row again
func TestRecordReplacedFileThatTheRowNamesIsKept(t *testing.T) {
	f := newPatchFixture(t)
	r := f.find()
	r.Set("doc", patchFile(t, "first"))
	f.save(f.app, r)
	first := r.GetString("doc")
	f.must(f.app.RunInTransaction(func(tx core.App) error {
		r.Set("doc", patchFile(t, "second"))
		f.save(tx, r)
		_, err := tx.DB().NewQuery("UPDATE patched SET doc = '" + first + "'").Execute()
		return err
	}))
	f.filesExist()
}

// endings run fn in a transaction that is committed, rolled back, or has only a
// savepoint rolled back
func (f *patchFixture) rolledBack(savepoint bool, fn func(app core.App)) {
	f.t.Helper()
	abort := func(app core.App) error { fn(app); return errAbort }
	if !savepoint {
		if err := f.app.RunInTransaction(abort); err == nil {
			f.t.Fatal("expected an error")
		}
		return
	}
	f.must(f.app.RunInTransaction(func(tx core.App) error {
		if err := tx.RunInTransaction(abort); err == nil {
			f.t.Fatal("expected an error")
		}
		return nil
	}))
}
