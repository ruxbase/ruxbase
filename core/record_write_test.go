package core_test

import (
	"errors"
	"slices"
	"testing"

	"ganigeorgiev.com/pocketbase/dbx"
	"github.com/AbdullahZaher/ruxbase/core"
	"github.com/AbdullahZaher/ruxbase/tests"
	"github.com/AbdullahZaher/ruxbase/tools/filesystem"
)

// ruxbase: armed record updates, which keep the concurrent changes

var errAbort = errors.New("abort")

type patchFixture struct {
	t          *testing.T
	app        *tests.TestApp
	collection *core.Collection
	id         string
}

func newPatchFixture(t *testing.T) *patchFixture {
	t.Helper()
	app, err := tests.NewTestApp()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(app.Cleanup)

	collection := core.NewBaseCollection("patched")
	collection.Fields.Add(
		&core.TextField{Name: "title"},
		&core.NumberField{Name: "n"},
		&core.SelectField{Name: "tags", MaxSelect: 4, Values: []string{"a", "b", "c", "d"}},
		&core.FileField{Name: "files", MaxSelect: 10, MaxSize: 1 << 20},
		&core.FileField{Name: "doc", MaxSelect: 1, MaxSize: 1 << 20},
	)
	if err := app.Save(collection); err != nil {
		t.Fatal(err)
	}

	record := core.NewRecord(collection)
	record.Set("n", 5)
	if err := app.Save(record); err != nil {
		t.Fatal(err)
	}

	return &patchFixture{t: t, app: app, collection: collection, id: record.Id}
}

func (f *patchFixture) find() *core.Record {
	f.t.Helper()
	record, err := f.app.FindRecordById(f.collection, f.id)
	if err != nil {
		f.t.Fatal(err)
	}
	return record
}

// patched returns a loaded record with the resolved modifiers bound to it, as
// the record update API does.
func (f *patchFixture) patched(ops ...core.RecordPatchOp) *core.Record {
	f.t.Helper()
	record := f.find()
	base := record.Fresh()
	for _, op := range ops {
		record.SetIfFieldExists(op.Key, op.Value)
	}
	core.BindRecordPatch(record, base, ops, nil)
	return record
}

func (f *patchFixture) foreign(set string) {
	f.t.Helper()
	_, err := f.app.DB().NewQuery("UPDATE patched SET " + set + " WHERE id = {:id}").
		Bind(dbx.Params{"id": f.id}).Execute()
	if err != nil {
		f.t.Fatal(err)
	}
}

func (f *patchFixture) save(app core.App, record *core.Record) {
	f.t.Helper()
	if err := app.Save(record); err != nil {
		f.t.Fatal(err)
	}
}

func increment(n int) core.RecordPatchOp { return core.RecordPatchOp{Key: "n+", Value: n} }

// the modifiers were resolved from an older read than the loaded record
func TestRecordPatchResolvedFromAnOlderRead(t *testing.T) {
	f := newPatchFixture(t)

	older := f.find()
	f.foreign("n = 15")
	record := f.find()
	record.Set("n", 6)
	core.BindRecordPatch(record, older, []core.RecordPatchOp{increment(1)}, nil)
	f.save(f.app, record)

	if n := f.find().GetInt("n"); n != 16 {
		t.Fatalf("expected 16, got %d", n)
	}
}

// the written values are in the record at once, the values of others only
// after the commit
func TestRecordPatchLoadsOtherValuesAfterCommit(t *testing.T) {
	for _, rollback := range []bool{false, true} {
		f := newPatchFixture(t)
		record := f.patched(increment(1))
		f.foreign("n = 15, title = 'other'")

		err := f.app.RunInTransaction(func(txApp core.App) error {
			f.save(txApp, record)
			if n, title := record.GetInt("n"), record.GetString("title"); n != 16 || title != "" {
				t.Fatalf("rollback=%v: expected 16 and no title, got %d and %q", rollback, n, title)
			}
			if rollback {
				return errAbort
			}
			return nil
		})
		if rollback != errors.Is(err, errAbort) {
			t.Fatal(err)
		}

		if rollback {
			if n := record.GetInt("n"); n != 6 || f.find().GetInt("n") != 15 {
				t.Fatalf("expected nothing to be stored, got %d and %d", n, f.find().GetInt("n"))
			}
			f.save(f.app, record) // the write is guarded again
		}

		if n, stored := record.GetInt("n"), f.find().GetInt("n"); n != 16 || stored != 16 {
			t.Fatalf("rollback=%v: expected 16, got %d and stored %d", rollback, n, stored)
		}
		if title := record.GetString("title"); title != "other" {
			t.Fatalf("rollback=%v: expected the committed title, got %q", rollback, title)
		}

		f.save(f.app, record)
		if n := f.find().GetInt("n"); n != 16 {
			t.Fatalf("rollback=%v: the modifier was applied again, got %d", rollback, n)
		}
	}
}

// setting another value ends the modifier, a modifier on top is kept
func TestRecordPatchModifierEndsOnAnotherValue(t *testing.T) {
	for _, s := range []struct {
		name     string
		change   func(r *core.Record)
		expected int
	}{
		{"same value", func(r *core.Record) { r.Set("n", 6) }, 16},
		{"modifier on top", func(r *core.Record) { r.Set("n+", 1) }, 17},
		{"another value", func(r *core.Record) { r.Set("n", 2) }, 2},
		{"another value and back", func(r *core.Record) { r.Set("n", 2); r.Set("n", 6) }, 6},
		{"modifier on another value", func(r *core.Record) { r.Set("n", 2); r.Set("n+", 1) }, 3},
		{"raw value", func(r *core.Record) { r.SetRaw("n", float64(2)) }, 2},
	} {
		t.Run(s.name, func(t *testing.T) {
			f := newPatchFixture(t)
			record := f.patched(increment(1))
			f.foreign("n = 15")
			s.change(record)
			f.save(f.app, record)

			if n := f.find().GetInt("n"); n != s.expected {
				t.Fatalf("expected %d, got %d", s.expected, n)
			}
		})
	}
}

// only the first successful write of the record or of its clones is guarded
func TestRecordPatchGuardsOneWrite(t *testing.T) {
	f := newPatchFixture(t)
	record := f.patched(increment(1))
	clone := record.Clone()
	f.foreign("title = 'first'")
	f.save(f.app, clone)

	if title := f.find().GetString("title"); title != "first" {
		t.Fatalf("expected the guarded write to keep the title, got %q", title)
	}

	f.foreign("title = 'second'")
	f.save(f.app, record) // a regular save of the whole record

	if stored := f.find(); stored.GetString("title") != "" || stored.GetInt("n") != 6 {
		t.Fatalf("expected a regular save, got %q and %d", stored.GetString("title"), stored.GetInt("n"))
	}
}

// a modifier on top of an already written one is applied to the stored value
func TestRecordPatchModifierAfterSave(t *testing.T) {
	f := newPatchFixture(t)
	record := f.patched(increment(1))
	f.foreign("n = 15")

	err := f.app.RunInTransaction(func(txApp core.App) error {
		f.save(txApp, record)
		record.Set("n+", 10)
		f.save(txApp, record)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}

	if n := f.find().GetInt("n"); n != 26 {
		t.Fatalf("expected 26, got %d", n)
	}
}

func patchFile(t *testing.T, name string) *filesystem.File {
	t.Helper()
	file, err := filesystem.NewFileFromBytes([]byte(name), name+".txt")
	if err != nil {
		t.Fatal(err)
	}
	return file
}

// sameFiles checks that the record names exactly the stored files.
func (f *patchFixture) sameFiles(count int) {
	f.t.Helper()
	record := f.find()
	names := slices.Concat(record.GetStringSlice("files"), record.GetStringSlice("doc"))
	fsys, err := f.app.NewFilesystem()
	if err != nil {
		f.t.Fatal(err)
	}
	defer func() { _ = fsys.Close() }()
	objects, err := fsys.List(record.BaseFilesPath() + "/")
	if err != nil {
		f.t.Fatal(err)
	}
	var stored []string
	for _, object := range objects {
		stored = append(stored, object.Key[len(record.BaseFilesPath())+1:])
	}
	slices.Sort(names)
	slices.Sort(stored)
	if len(names) != count || !slices.Equal(names, stored) {
		f.t.Fatalf("expected %d files; record %v, storage %v", count, names, stored)
	}
}

func TestRecordPatchFileSecondSaveInTransaction(t *testing.T) {
	f := newPatchFixture(t)
	record := f.patched(core.RecordPatchOp{Key: "files+", Value: patchFile(t, "mine")})
	other := f.find()
	other.Set("files", patchFile(t, "theirs"))
	f.save(f.app, other)

	err := f.app.RunInTransaction(func(txApp core.App) error {
		f.save(txApp, record)
		record.Set("title", "second")
		f.save(txApp, record)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}

	f.sameFiles(2)
	if names := record.GetStringSlice("files"); len(names) != 2 {
		t.Fatalf("expected the committed files, got %v", names)
	}
}

// the upload that a replay drops is removed also after a rollback
func TestRecordPatchDroppedUploadAfterRollback(t *testing.T) {
	for _, rollback := range []bool{false, true} {
		f := newPatchFixture(t)
		record := f.patched(core.RecordPatchOp{Key: "+doc", Value: patchFile(t, "mine")})
		other := f.find()
		other.Set("doc", patchFile(t, "theirs"))
		f.save(f.app, other)

		err := f.app.RunInTransaction(func(txApp core.App) error {
			f.save(txApp, record)
			if rollback {
				return errAbort
			}
			return nil
		})
		if rollback != errors.Is(err, errAbort) {
			t.Fatal(err)
		}

		f.sameFiles(1)
	}
}

func TestRecordPatchOfMissingRecordRemovesUploads(t *testing.T) {
	for _, mode := range []string{"plain upload", "modifier"} {
		f := newPatchFixture(t)
		var record *core.Record
		if mode == "modifier" {
			record = f.patched(core.RecordPatchOp{Key: "files+", Value: patchFile(t, "mine")})
		} else {
			record = f.find()
			core.ArmRecordWrite(record)
			record.Set("title", "x")
			record.Set("files", patchFile(t, "mine"))
		}
		if err := f.app.Delete(f.find()); err != nil {
			t.Fatal(err)
		}

		f.save(f.app, record)

		fsys, err := f.app.NewFilesystem()
		if err != nil {
			t.Fatal(err)
		}
		objects, err := fsys.List(record.BaseFilesPath() + "/")
		_ = fsys.Close()
		if err != nil || len(objects) != 0 {
			t.Fatalf("%s: expected no files, got %d (%v)", mode, len(objects), err)
		}
	}
}

func TestRecordPartialSaveKeepsFilesOfUnknownOutcome(t *testing.T) {
	for _, s := range []struct {
		name, reply string
		replay      bool
	}{
		{"single statement", "UPDATE 1\x00", false},
		{"replay commit", "COMMIT\x00", true},
	} {
		t.Run(s.name, func(t *testing.T) {
			app, proxy, collection := newOutcomeApp(t)

			record := core.NewRecord(collection)
			record.Set("title", "a")
			setDoc(t, record, "first")
			if err := app.Save(record); err != nil {
				t.Fatal(err)
			}
			record, err := app.FindRecordById(collection, record.Id)
			if err != nil {
				t.Fatal(err)
			}
			core.ArmRecordWrite(record)
			file := setDoc(t, record, "second")
			if s.replay {
				_, err := app.DB().NewQuery("UPDATE outcome SET doc='' WHERE id={:id}").
					Bind(dbx.Params{"id": record.Id}).Execute()
				if err != nil {
					t.Fatal(err)
				}
			}

			proxy.DropOnReply("", s.reply)
			if err := app.Save(record); err == nil || !proxy.Dropped() {
				t.Fatalf("expected a lost reply, got %v", err)
			}

			var stored string
			if err := app.DB().NewQuery("SELECT doc FROM outcome WHERE id={:id}").Bind(dbx.Params{"id": record.Id}).Row(&stored); err != nil {
				t.Fatal(err)
			}
			if stored != file.Name || !storedFileExists(app, record, stored) {
				t.Fatalf("the committed record references a missing file %q", stored)
			}
		})
	}
}

// a rolled back nested save must not leave its row in the record
func TestRecordPatchRolledBackNestedSave(t *testing.T) {
	f := newPatchFixture(t)
	record := f.find()
	core.ArmRecordWrite(record)
	record.Set("n", 6)

	err := f.app.RunInTransaction(func(txApp core.App) error {
		f.save(txApp, record)
		err := txApp.RunInTransaction(func(nested core.App) error {
			_, err := nested.DB().NewQuery("UPDATE patched SET title = 'rolled back'").Execute()
			if err != nil {
				return err
			}
			f.save(nested, record)
			return errAbort
		})
		if !errors.Is(err, errAbort) {
			return err
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}

	if title := record.GetString("title"); title != "" {
		t.Fatalf("loaded a rolled back value %q", title)
	}
}

// A record that this instance created is changed back to a zero value and saved by RevokeUserSession.
func TestRecordInternalSaveKeepsZeroValueOfCreatedRecord(t *testing.T) {
	app := newPatchFixture(t).app
	col, _ := app.FindCollectionByNameOrId("users")
	r := core.NewRecord(col)
	r.SetEmail("armed@example.com")
	r.SetPassword("Passw0rd1")
	r.Set("name", "x")
	r.SetVerified(true)
	if err := app.Save(r); err != nil {
		t.Fatal(err)
	}

	r.SetVerified(false)
	r.Set("name", "")
	if err := app.RevokeUserSession(r); err != nil {
		t.Fatal(err)
	}
	s, _ := app.FindRecordById("users", r.Id)
	if s.Verified() || s.GetString("name") != "" {
		t.Errorf("stored verified=%v name=%q, want false and empty", s.Verified(), s.GetString("name"))
	}
}

// A disarmed record stays disarmed when an earlier armed save is rolled back.
func TestRecordDisarmSurvivesRollback(t *testing.T) {
	f := newPatchFixture(t)
	record := f.find()
	core.ArmRecordWrite(record)
	record.Set("title", "mine")
	err := f.app.RunInTransaction(func(txApp core.App) error {
		if err := txApp.Save(record); err != nil {
			return err
		}
		core.DisarmRecordWrite(record)
		return errAbort
	})
	if !errors.Is(err, errAbort) {
		t.Fatal(err)
	}
	other := f.find()
	other.Set("n", 42)
	if err := f.app.Save(other); err != nil {
		t.Fatal(err)
	}
	if err := f.app.Save(record); err != nil {
		t.Fatal(err)
	}
	if stored := f.find(); stored.GetInt("n") != 5 {
		t.Fatalf("expected a regular save of all columns, got n=%d", stored.GetInt("n"))
	}
}
