package core_test

// ruxbase: a modifier is relative only to a value that is stored, and a copy
// that is taken while a write is open asks the database whether it was stored

import (
	"slices"
	"testing"
	"time"

	"github.com/AbdullahZaher/ruxbase/core"
)

func TestRecordModifierOnAValueThatWasRolledBack(t *testing.T) {
	for name, savepoint := range map[string]bool{"transaction": false, "savepoint": true} {
		t.Run(name, func(t *testing.T) {
			t.Run("set and saved, then a modifier", func(t *testing.T) {
				f := newPatchFixture(t)
				r := f.request("title", "x")
				f.save(f.app, r)
				f.rolledBack(savepoint, func(app core.App) {
					r.Set("n", 100)
					f.save(app, r)
					r.Set("n+", 1)
					f.save(app, r)
					r.Set("n+", 1)
				})
				f.save(f.app, r)
				f.expect("x", 102)
			})
			t.Run("value of the request, then a modifier", func(t *testing.T) {
				f := newPatchFixture(t)
				r := f.request("tags", []string{"a", "b"})
				var c *core.Record
				f.rolledBack(savepoint, func(app core.App) {
					f.save(app, r)
					r.Set("tags+", "c")
					c = r.Clone()
				})
				f.save(f.app, c)
				if tags := f.find().GetStringSlice("tags"); !slices.Equal(tags, []string{"a", "b", "c"}) {
					t.Fatalf("expected a, b, c, got %v", tags)
				}
			})
			t.Run("only modifiers stay pending once", func(t *testing.T) {
				f := newPatchFixture(t)
				r := f.patched(increment(1))
				f.rolledBack(savepoint, func(app core.App) {
					f.save(app, r)
					r.Set("n+", 1)
					f.save(app, r)
				})
				f.foreign("n = 15")
				f.save(f.app, r)
				f.save(f.app, r)
				f.expect("", 17)
			})
			t.Run("files", func(t *testing.T) {
				f := newPatchFixture(t)
				r := f.request("files", patchFile(t, "first"))
				f.rolledBack(savepoint, func(app core.App) {
					f.save(app, r)
					r.Set("files+", patchFile(t, "second"))
					f.save(app, r)
				})
				// the uploads of the rolled back save are refused as new names
				if f.app.Save(r) == nil {
					t.Fatal("expected a validation error")
				}
				f.must(f.app.SaveNoValidate(r))
				f.sameFiles(2)
			})
		})
	}
}

// a committed value stays the base of the modifier
func TestRecordModifierOnACommittedValue(t *testing.T) {
	f := newPatchFixture(t)
	r := f.request("title", "x")
	var c *core.Record
	f.must(f.app.RunInTransaction(func(tx core.App) error {
		r.Set("n", 100)
		f.save(tx, r)
		r.Set("n+", 1)
		c = r.Clone()
		return nil
	}))
	f.foreign("n = 200")
	f.save(f.app, c)
	f.expect("x", 201)
}

// the copy is saved after the commit, before the instance knows of it
func TestRecordCopySavedRightAfterCommit(t *testing.T) {
	for name, prepare := range map[string]func(f *patchFixture) *core.Record{
		"modifier": func(f *patchFixture) *core.Record { return f.patched(increment(1)) },
		"value":    func(f *patchFixture) *core.Record { return f.request("title", "mine") },
	} {
		t.Run(name, func(t *testing.T) {
			f := newPatchFixture(t)
			r := prepare(f)
			want := 5
			if name == "modifier" {
				want = 6
			}
			f.must(f.app.RunInTransaction(func(tx core.App) error {
				f.save(tx, r)
				c := r.Clone()
				tx.TxInfo().BeforeComplete(func() {
					f.foreign("title = 'other'")
					f.save(f.app, c)
				})
				return nil
			}))
			f.expect("other", want)
		})
	}
}

func TestRecordCopiesSavedDuringCommit(t *testing.T) {
	f := newPatchFixture(t)
	const rounds, copies = 40, 6
	for range rounds {
		f.foreign("n = 5, title = ''")
		r := f.patched(increment(1))
		done := make(chan error, copies)
		f.must(f.app.RunInTransaction(func(tx core.App) error {
			f.save(tx, r)
			for range copies {
				c := r.Clone()
				go func() { done <- f.app.Save(c) }()
			}
			time.Sleep(5 * time.Millisecond)
			return nil
		}))
		for range copies {
			f.must(<-done)
		}
		f.expect("", 6)
	}
}
