package core_test

// ruxbase: every save decides afresh what a modifier is relative to.

import (
	"errors"
	"slices"
	"testing"

	"ganigeorgiev.com/pocketbase/dbx"
	"github.com/AbdullahZaher/ruxbase/core"
)

// The value under a modifier that a copy has stored is rolled back with it.
func TestRecordModifierOnValueStoredByRolledBackCopy(t *testing.T) {
	for _, savepoint := range []bool{false, true} {
		f := newPatchFixture(t)
		record := f.request("n", 100)
		clone := record.Clone()
		f.rolledBack(false, func(tx core.App) {
			f.save(tx, record)
			record.Set("n+", 1)
		})
		f.rolledBack(savepoint, func(tx core.App) {
			f.save(tx, clone)
			f.save(tx, record)
		})
		f.save(f.app, record)
		if n := f.find().GetInt("n"); n != 101 {
			t.Errorf("savepoint=%v: expected 101, got %d", savepoint, n)
		}
	}
}

// A modifier that is set after the record has left out its value is relative.
func TestRecordModifierAfterValueStoredByCopy(t *testing.T) {
	cases := []struct {
		column, modifier, foreign, check string
		value, added                     any
	}{
		{"n", "n+", "n = n + 100", "n = 5101", 5000, 1},
		{"tags", "tags+", `tags = '["a","b"]'`, `tags = '["a","b","c"]'`, []string{"a"}, "c"},
	}
	for _, c := range cases {
		for _, tx := range []bool{false, true} {
			f := newPatchFixture(t)
			record := f.request(c.column, c.value)
			f.save(f.app, record.Clone())
			f.foreign(c.foreign)
			run := func(app core.App) error {
				f.save(app, record)
				record.Set(c.modifier, c.added)
				f.save(app, record)
				return nil
			}
			if tx {
				f.must(f.app.RunInTransaction(run))
			} else {
				f.must(run(f.app))
			}
			f.expectRow(c.check)
		}
	}
}

func (f *patchFixture) expectRow(condition string) {
	f.t.Helper()
	var ok bool
	err := f.app.DB().NewQuery("SELECT " + condition + " FROM patched WHERE id = {:id}").
		Bind(dbx.Params{"id": f.id}).Row(&ok)
	f.must(err)
	if !ok {
		f.t.Errorf("expected %s", condition)
	}
}

// A replaced file isn't uploaded again by a save that leaves its column out.
func TestRecordReplacedFileStaysRemoved(t *testing.T) {
	f := newPatchFixture(t)
	record := f.request("doc", patchFile(t, "first"))
	clone := record.Clone()
	f.save(f.app, record)
	name := f.find().GetString("doc")

	clone.Set("doc", patchFile(t, "second"))
	f.save(f.app, clone)
	record.Set("title", "x")
	f.save(f.app, record)

	if f.exists(record, name) {
		t.Fatal("expected the replaced file to stay removed")
	}
}

// A value that the instance sets again is stored, also if it was replaced.
func TestRecordIdentityValueSetAgain(t *testing.T) {
	const first, second = "first@example.com", "second@example.com"
	key := func(c byte) string { return string(slices.Repeat([]byte{c}, 50)) }

	for kind, prepare := range loadedKinds {
		for mode := range saveModes {
			for _, column := range []string{core.FieldNameEmail, core.FieldNameTokenKey} {
				values := []string{first, second, first}
				if column == core.FieldNameTokenKey {
					values = []string{key('a'), key('b'), key('a')}
				}
				t.Run(kind+"/"+mode+"/"+column, func(t *testing.T) {
					f := newIdentityFixture(t, "users")
					f.grantScoped()
					record := f.load()
					prepare(record)
					_ = record.Clone()

					f.must(saveModes[mode](f.app, func(app core.App) error {
						for _, value := range values {
							record.Set(column, value)
							if err := app.Save(record); err != nil {
								return err
							}
						}
						return nil
					}))

					if got := f.loadId(record.Id).GetString(column); got != values[2] {
						t.Fatalf("expected %q to be stored, got %q", values[2], got)
					}
				})
			}
		}
	}
}

// A copy that still holds a replaced address doesn't store it, also if the row
// is back at the address that the copy was loaded with.
func TestRecordCopyDoesNotStoreAddressAfterSetBack(t *testing.T) {
	const second = "second@example.com"

	for kind, prepare := range loadedKinds {
		t.Run(kind, func(t *testing.T) {
			f := newIdentityFixture(t, "users")
			record := f.load()
			prepare(record)
			original := record.Email()
			record.SetEmail(second)
			clone := record.Clone()
			f.must(f.app.Save(record))
			record.SetEmail(original)
			f.must(f.app.Save(record))

			// a login record is refused after its key was renewed
			if err := f.app.Save(clone); err != nil && !errors.Is(err, core.ErrRecordChanged) {
				t.Fatal(err)
			}
			if got := f.loadId(record.Id).Email(); got != original {
				t.Fatalf("expected %q, got %q", original, got)
			}
		})
	}
}

// An address that a copy has only stored again isn't news: the instance that
// knows it can set an earlier one.
func TestRecordIdentityValueSetAgainAfterCopyStoredTheKnownOne(t *testing.T) {
	const first, second = "first@example.com", "second@example.com"

	for kind, prepare := range loadedKinds {
		for _, mode := range []string{"transaction", "scoped"} {
			t.Run(kind+"/"+mode, func(t *testing.T) {
				f := newIdentityFixture(t, "users")
				f.grantScoped()
				record := f.load()
				prepare(record)

				f.must(saveModes[mode](f.app, func(app core.App) error {
					record.SetEmail(first)
					if err := app.Save(record); err != nil {
						return err
					}
					record.SetEmail(second)
					clone := record.Clone()
					if err := app.Save(record); err != nil {
						return err
					}
					clone.Set("name", "copy")
					if err := app.Save(clone); err != nil {
						return err
					}
					record.SetEmail(first)
					return app.Save(record)
				}))

				if got := f.loadId(record.Id).Email(); got != first {
					t.Fatalf("expected %q to be stored, got %q", first, got)
				}
			})
		}
	}
}
