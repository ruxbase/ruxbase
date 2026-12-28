package core_test

// ruxbase: every save of the record of a request keeps the changes of others,
// see record_base.go

import (
	"testing"

	"github.com/AbdullahZaher/ruxbase/core"
)

// request returns a loaded record that was changed and armed, as the record
// update API does with a plain change.
func (f *patchFixture) request(key string, value any) *core.Record {
	f.t.Helper()
	record := f.find()
	core.ArmRecordWrite(record)
	record.Set(key, value)
	return record
}

func (f *patchFixture) expect(title string, n int) {
	f.t.Helper()
	stored := f.find()
	if stored.GetString("title") != title || stored.GetInt("n") != n {
		f.t.Fatalf("expected %q and %d, got %q and %d", title, n, stored.GetString("title"), stored.GetInt("n"))
	}
}

// a hook saves a clone before the next handler saves the record, while another
// request changes another field
func TestRecordLaterSaveCloneBeforeNext(t *testing.T) {
	f := newPatchFixture(t)
	first := f.request("title", "first")
	second := f.request("n", 9)
	clone := first.Clone()

	f.save(f.app, clone)
	f.save(f.app, second)
	f.save(f.app, first)

	f.expect("first", 9)
}

func TestRecordLaterSaveNextBeforeClone(t *testing.T) {
	f := newPatchFixture(t)
	first := f.request("title", "first")
	clone := first.Clone()

	f.save(f.app, first)
	f.foreign("n = 9")
	f.save(f.app, clone)
	f.save(f.app, first.Clone())

	f.expect("first", 9)
}

func TestRecordLaterSaveTwice(t *testing.T) {
	f := newPatchFixture(t)
	record := f.request("title", "mine")

	f.save(f.app, record)
	f.foreign("n = 9")
	record.Set("title", "again")
	f.save(f.app, record)
	f.foreign("title = 'other'")
	f.save(f.app, record) // empty

	f.expect("other", 9)
}

// the counters are exact in every order of the saves
func TestRecordLaterSaveCounters(t *testing.T) {
	for name, saves := range map[string][]int{
		"record twice":          {0, 0},
		"copy, record":          {1, 0},
		"record, copy":          {0, 1},
		"record, copy, record":  {0, 1, 0},
		"copy, record, copy":    {1, 0, 1},
		"two copies and record": {1, 2, 0, 1},
	} {
		t.Run(name, func(t *testing.T) {
			f := newPatchFixture(t)
			record := f.patched(increment(1))
			records := []*core.Record{record, record.Clone(), record.Fresh()}
			for _, i := range saves {
				f.save(f.app, records[i])
				f.foreign("n = n + 10")
			}

			f.expect("", 6+10*len(saves))
		})
	}
}

// a change that the record shares with its copy is not stored again after
// another writer replaced it
func TestRecordLaterSaveSharedChange(t *testing.T) {
	for _, s := range []struct {
		name     string
		change   func(f *patchFixture, record, clone *core.Record)
		expected string
	}{
		{"replaced", func(f *patchFixture, r, c *core.Record) { f.foreign("title = 'other'") }, "other"},
		{"set back by hand", func(f *patchFixture, r, c *core.Record) { f.foreign("title = ''") }, "mine"},
		{"another new value", func(f *patchFixture, r, c *core.Record) {
			f.foreign("title = 'other'")
			c.Set("title", "new")
		}, "new"},
	} {
		t.Run(s.name, func(t *testing.T) {
			f := newPatchFixture(t)
			record := f.request("title", "mine")
			clone := record.Clone()

			f.save(f.app, record)
			s.change(f, record, clone)
			f.save(f.app, clone)

			f.expect(s.expected, 5)
		})
	}
}
