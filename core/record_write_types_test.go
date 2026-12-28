package core_test

// ruxbase: later saves of a request record leave the columns of every type, and
// behave the same in transactions

import (
	"errors"
	"testing"

	"ganigeorgiev.com/pocketbase/dbx"
	"github.com/AbdullahZaher/ruxbase/core"
	"github.com/AbdullahZaher/ruxbase/tests"
	"github.com/AbdullahZaher/ruxbase/tools/types"
)

type typedFixture struct {
	*patchFixture
	parents []string
}

// the values that a request sets, the json and date in another notation than
// PostgreSQL returns
func (f *typedFixture) values() map[string]any {
	return map[string]any{
		"title": "mine",
		"json":  types.JSONRaw(`{"bb":1.50,  "a":[2,1]}`),
		"date":  "2030-01-02T03:04:05.006+02:00",
		"n":     7.25,
		"sel":   "b",
		"rel":   []string{f.parents[1], f.parents[0]},
		"geo":   types.GeoPoint{Lon: 10.5, Lat: -3},
		"vec":   []float32{0.1, 2, -3},
	}
}

// none of them is a loaded value (a bool has no third value)
func (f *typedFixture) otherValues() string {
	return `title = 'other', json = '{"other": true}', date = '2040-01-01 00:00:00.000Z', n = 100,
		bool = true, sel = 'c', rel = '["` + f.parents[0] + `"]', geo = '{"lon":1,"lat":1}', vec = '[9,9,9]'`
}

func newTypedFixture(t *testing.T) *typedFixture {
	t.Helper()
	app, err := tests.NewTestApp()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(app.Cleanup)

	parents := core.NewBaseCollection("parents")
	if err := app.Save(parents); err != nil {
		t.Fatal(err)
	}
	collection := core.NewBaseCollection("patched")
	collection.Fields.Add(
		&core.TextField{Name: "title"},
		&core.NumberField{Name: "n"},
		&core.JSONField{Name: "json"},
		&core.DateField{Name: "date"},
		&core.BoolField{Name: "bool"},
		&core.SelectField{Name: "sel", MaxSelect: 1, Values: []string{"a", "b", "c"}},
		&core.RelationField{Name: "rel", CollectionId: parents.Id, MaxSelect: 5},
		&core.GeoPointField{Name: "geo"},
		&core.VectorField{Name: "vec", Dimensions: 3},
		&core.AutodateField{Name: "created", OnCreate: true},
		&core.AutodateField{Name: "updated", OnCreate: true, OnUpdate: true},
		&core.TextField{Name: "untouched"},
	)
	if err := app.Save(collection); err != nil {
		t.Fatal(err)
	}

	f := &typedFixture{patchFixture: &patchFixture{t: t, app: app, collection: collection}}
	for range 2 {
		parent := core.NewRecord(parents)
		if err := app.Save(parent); err != nil {
			t.Fatal(err)
		}
		f.parents = append(f.parents, parent.Id)
	}
	record := core.NewRecord(collection)
	if err := app.Save(record); err != nil {
		t.Fatal(err)
	}
	f.id = record.Id

	return f
}

func (f *typedFixture) change(app core.App, set string) {
	f.t.Helper()
	_, err := app.DB().NewQuery("UPDATE patched SET " + set + " WHERE id = {:id}").
		Bind(dbx.Params{"id": f.id}).Execute()
	if err != nil {
		f.t.Fatal(err)
	}
}

// row returns the stored columns as text, without the autodate ones.
func (f *typedFixture) row(app core.App) string {
	f.t.Helper()
	var result string
	err := app.DB().NewQuery("SELECT (to_jsonb(patched) - 'updated' - 'created')::text FROM patched WHERE id = {:id}").
		Bind(dbx.Params{"id": f.id}).Row(&result)
	if err != nil {
		f.t.Fatal(err)
	}
	return result
}

func (f *typedFixture) requestAll() *core.Record {
	f.t.Helper()
	record := f.find()
	core.ArmRecordWrite(record)
	record.Load(f.values())
	return record
}

func TestRecordLaterSaveKeepsEveryType(t *testing.T) {
	saves := map[string]func(f *typedFixture, records []*core.Record){
		"twice":         func(f *typedFixture, r []*core.Record) { f.save(f.app, r[0]) },
		"copy":          func(f *typedFixture, r []*core.Record) { f.save(f.app, r[1]) },
		"fresh copy":    func(f *typedFixture, r []*core.Record) { f.save(f.app, r[2]) },
		"later copy":    func(f *typedFixture, r []*core.Record) { f.save(f.app, r[0].Clone()) },
		"two copies":    func(f *typedFixture, r []*core.Record) { f.save(f.app, r[1]); f.save(f.app, r[2]) },
		"not validated": func(f *typedFixture, r []*core.Record) { f.must(f.app.SaveNoValidate(r[0])) },
		"in a transaction": func(f *typedFixture, r []*core.Record) {
			f.must(f.app.RunInTransaction(func(tx core.App) error { f.save(tx, r[0]); return tx.Save(r[1]) }))
		},
	}
	for name, save := range saves {
		t.Run(name, func(t *testing.T) {
			f := newTypedFixture(t)
			record := f.requestAll()
			records := []*core.Record{record, record.Clone(), record.Fresh()}
			f.save(f.app, record)
			f.change(f.app, f.otherValues())
			expected := f.row(f.app)

			save(f, records)

			if got := f.row(f.app); got != expected {
				t.Fatalf("expected\n%s\ngot\n%s", expected, got)
			}
		})
	}
}

// the other writer and the saves in one transaction or savepoint
func TestRecordLaterSaveInTransaction(t *testing.T) {
	for name, run := range map[string]func(app core.App, fn func(tx core.App) error) error{
		"transaction": func(app core.App, fn func(tx core.App) error) error { return app.RunInTransaction(fn) },
		"savepoint": func(app core.App, fn func(tx core.App) error) error {
			return app.RunInTransaction(func(tx core.App) error { return tx.RunInTransaction(fn) })
		},
		"auxiliary": func(app core.App, fn func(tx core.App) error) error {
			return app.RunInTransaction(func(tx core.App) error { return tx.AuxRunInTransaction(fn) })
		},
	} {
		t.Run(name, func(t *testing.T) {
			f := newTypedFixture(t)
			record := f.requestAll()
			var expected string
			f.must(run(f.app, func(tx core.App) error {
				f.save(tx, record)
				f.change(tx, f.otherValues())
				expected = f.row(tx)
				copied := record.Clone()
				f.save(tx, record)
				f.save(tx, copied)
				return nil
			}))
			f.save(f.app, record)

			if got := f.row(f.app); got != expected {
				t.Fatalf("expected\n%s\ngot\n%s", expected, got)
			}
		})
	}
}

// a save after a rollback stores the changes again, the other columns stay
func TestRecordLaterSaveAfterRolledBackSave(t *testing.T) {
	for name, nested := range map[string]bool{"transaction": false, "savepoint": true} {
		t.Run(name, func(t *testing.T) {
			f := newTypedFixture(t)
			record := f.requestAll()
			copied := record.Clone()
			rolledBack := func(tx core.App) error {
				f.save(tx, record)
				return errAbort
			}
			if nested {
				f.must(f.app.RunInTransaction(func(tx core.App) error {
					if err := tx.RunInTransaction(rolledBack); !errors.Is(err, errAbort) {
						return err
					}
					return nil
				}))
			} else if err := f.app.RunInTransaction(rolledBack); !errors.Is(err, errAbort) {
				t.Fatal(err)
			}
			f.change(f.app, "untouched = 'kept'")

			f.save(f.app, copied)
			stored := f.find()
			f.save(f.app, record)

			if stored.GetString("title") != "mine" || f.find().GetString("untouched") != "kept" {
				t.Fatalf("got %s", f.row(f.app))
			}
		})
	}
}

// an earlier committed save of the record stays its base after a rolled back one
func TestRecordLaterSaveRolledBackAfterCommitted(t *testing.T) {
	f := newPatchFixture(t)
	record := f.patched(increment(1))
	f.save(f.app, record)
	f.foreign("n = 15, title = 'other'")

	err := f.app.RunInTransaction(func(tx core.App) error {
		record.Set("n+", 2)
		record.Set("title", "undone")
		f.save(tx, record)
		return errAbort
	})
	if !errors.Is(err, errAbort) {
		t.Fatal(err)
	}
	f.expect("other", 15)
	record.Set("title", record.GetString("title")) // no change
	f.save(f.app, record)

	f.expect("undone", 17)
}

func TestRecordHookModifierOfRequestRecord(t *testing.T) {
	for name, s := range map[string]struct {
		change   func(f *patchFixture, r *core.Record)
		expected int
	}{
		"before the first save": {func(f *patchFixture, r *core.Record) {
			r.Set("n+", 1)
			f.foreign("n = 20")
		}, 21},
		"after a save": {func(f *patchFixture, r *core.Record) {
			f.save(f.app, r)
			f.foreign("n = 20")
			r.Set("n+", 1)
		}, 21},
		"each call once": {func(f *patchFixture, r *core.Record) {
			r.Set("n+", 1)
			copied := r.Clone()
			f.save(f.app, r)
			r.Set("n+", 2)
			f.save(f.app, r)
			f.foreign("n = 20")
			f.save(f.app, copied)
		}, 20},
		"copy after a save": {func(f *patchFixture, r *core.Record) {
			r.Set("n+", 1)
			f.save(f.app, r)
			copied := r.Clone()
			copied.Set("n+", 2)
			f.foreign("n = 20")
			f.save(f.app, copied)
			f.save(f.app, r)
		}, 22},
		"after an absolute value": {func(f *patchFixture, r *core.Record) {
			r.Set("n", 50)
			r.Set("n+", 1)
			f.foreign("n = 20")
		}, 51},
	} {
		t.Run(name, func(t *testing.T) {
			f := newPatchFixture(t)
			record := f.find()
			core.ArmRecordWrite(record)

			s.change(f, record)
			f.save(f.app, record)

			f.expect("", s.expected)
		})
	}
}

// the record of a login, which has no armed write
func TestRecordHookModifierOfLoginRecord(t *testing.T) {
	auth := newIdentityFixture(t, "users")
	collection, err := auth.app.FindCollectionByNameOrId("users")
	auth.must(err)
	collection.Fields.Add(&core.NumberField{Name: "n"})
	auth.must(auth.app.Save(collection))

	user := auth.load()
	core.GuardLoginIdentity(user)
	user.Set("n+", 1)
	auth.change(user.Id, func(o *core.Record) { o.Set("n", 20); o.Set("name", "other") })
	auth.must(auth.app.Save(user))
	auth.change(user.Id, func(o *core.Record) { o.Set("n+", 100) })
	user.SetEmailVisibility(!user.EmailVisibility())
	auth.must(auth.app.Save(user))

	if stored := auth.load(); stored.GetInt("n") != 121 || stored.GetString("name") != "other" {
		t.Fatalf("expected 121 and other, got %d and %q", stored.GetInt("n"), stored.GetString("name"))
	}
}

func TestRecordLaterSaveWithIgnoreUnchangedFields(t *testing.T) {
	f := newPatchFixture(t)
	record := f.request("title", "mine")
	record.IgnoreUnchangedFields(true)

	f.save(f.app, record)
	f.foreign("title = 'other', n = 9")
	f.save(f.app, record)
	record.Set("n", 3)
	f.save(f.app, record)

	f.expect("other", 3)
}

// a record that custom code loads itself writes all columns
func TestRecordLoadedByCustomCodeWritesAllColumns(t *testing.T) {
	f := newPatchFixture(t)
	record := f.find()
	record.Set("title", "mine")
	f.save(f.app, record)
	f.foreign("title = 'other', n = 9")

	f.save(f.app, record)

	f.expect("mine", 5)
}

func TestRecordLaterSaveOfRelationToDeletedRecord(t *testing.T) {
	f := newTypedFixture(t)
	record := f.requestAll()
	f.save(f.app, record)

	parent, err := f.app.FindRecordById("parents", f.parents[0])
	f.must(err)
	f.must(f.app.Delete(parent))
	record.Set("title", "again")
	f.must(f.app.SaveNoValidate(record))

	if ids := f.find().GetStringSlice("rel"); len(ids) != 1 || ids[0] != f.parents[1] {
		t.Fatalf("expected no orphan, got %v", ids)
	}
}

type titledProxy struct{ core.BaseRecordProxy }

func TestRecordLaterSaveOfProxy(t *testing.T) {
	f := newPatchFixture(t)
	proxy := &titledProxy{}
	proxy.SetProxyRecord(f.request("title", "mine"))

	f.must(f.app.Save(proxy))
	f.foreign("n = 9")
	f.must(f.app.Save(proxy))

	f.expect("mine", 9)
}

func (f *patchFixture) must(err error) {
	f.t.Helper()
	if err != nil {
		f.t.Fatal(err)
	}
}

func TestRecordLaterSaveScopedRole(t *testing.T) {
	f := newIdentityFixture(t, "users")
	f.grantScoped()
	r := f.load()
	core.ArmRecordWrite(r)
	r.Set("name", "mine")
	scope := core.TransactionScope{Role: core.RLSAuthenticatedRole}
	save := func(record *core.Record) {
		f.must(core.RunInScopedTransaction(f.app, scope, func(tx core.App) error { return tx.Save(record) }))
	}
	copied := r.Clone()

	save(r)
	f.change(r.Id, func(o *core.Record) { o.Set("name", "other") })
	save(copied)
	r.SetEmailVisibility(!r.EmailVisibility())
	save(r)

	if got := f.load().GetString("name"); got != "other" {
		t.Fatalf("expected the name to stay, got %q", got)
	}
}
