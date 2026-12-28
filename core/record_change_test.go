package core_test

// ruxbase: a save of a request record writes the changes of a column that are
// not stored yet, see record_change.go

import (
	"bytes"
	"testing"

	"github.com/AbdullahZaher/ruxbase/core"
	"github.com/AbdullahZaher/ruxbase/tools/types"
)

func TestRecordChangeRows(t *testing.T) {
	for _, s := range []struct {
		name string
		// act returns the record to save last
		act         func(f *patchFixture) *core.Record
		alone, with string // the stored title without and with another writer
	}{
		{"no change", func(f *patchFixture) *core.Record {
			record := f.find()
			core.ArmRecordWrite(record)
			return record
		}, "", "other"},
		{"stored by the instance", func(f *patchFixture) *core.Record {
			record := f.request("title", "mine")
			f.save(f.app, record)
			return record
		}, "mine", "other"},
		{"stored by a copy", func(f *patchFixture) *core.Record {
			record := f.request("title", "mine")
			f.save(f.app, record.Clone())
			return record
		}, "mine", "other"},
		{"a new value", func(f *patchFixture) *core.Record {
			return f.request("title", "mine")
		}, "mine", "mine"},
		{"takes back what a copy stored", func(f *patchFixture) *core.Record {
			record := f.request("title", "mine")
			f.save(f.app, record.Clone())
			record.Set("title", "")
			return record
		}, "", ""},
		{"takes back what was not stored", func(f *patchFixture) *core.Record {
			record := f.request("title", "mine")
			record.Set("title", "")
			return record
		}, "", "other"},
	} {
		for _, concurrent := range []bool{false, true} {
			name, expected := s.name, s.alone
			if concurrent {
				name, expected = name+"/another writer", s.with
			}
			t.Run(name, func(t *testing.T) {
				f := newPatchFixture(t)
				record := s.act(f)
				if concurrent {
					f.foreign("title = 'other'")
				}
				f.save(f.app, record)

				f.expect(expected, 5)
			})
		}
	}
}

// a value that another writer set back to the loaded one stays
func TestRecordChangeStaysSetBack(t *testing.T) {
	for name, save := range map[string]func(f *patchFixture, record, clone *core.Record){
		"instance": func(f *patchFixture, r, c *core.Record) { f.save(f.app, r) },
		"copy":     func(f *patchFixture, r, c *core.Record) { f.save(f.app, c) },
	} {
		t.Run(name, func(t *testing.T) {
			f := newPatchFixture(t)
			record := f.request("title", "mine")
			clone := record.Clone()
			f.save(f.app, record)
			f.foreign("title = ''")

			save(f, record, clone)

			f.expect("", 5)
		})
	}
}

// a value that is set again after another one is a new change
func TestRecordChangeSetAgain(t *testing.T) {
	f := newPatchFixture(t)
	record := f.request("title", "mine")
	clone := record.Clone()
	f.save(f.app, record)
	record.Set("title", "x")
	f.save(f.app, record)
	f.foreign("title = 'other'")
	record.Set("title", "mine")
	f.save(f.app, record)
	f.save(f.app, clone)

	f.expect("mine", 5)
}

func TestRecordChangeTakenBackByTwoHooks(t *testing.T) {
	f := newPatchFixture(t)
	record := f.request("title", "mine")
	record.Set("n", 7)
	f.save(f.app, record.Clone())

	record.Set("title", "")
	f.save(f.app, record.Clone())
	record.Set("n", 5)
	f.save(f.app, record)

	f.expect("", 5)
}

// a rollback makes the change unstored again
func TestRecordChangeTakenBackInTransaction(t *testing.T) {
	for _, abort := range []bool{false, true} {
		name := "committed"
		if abort {
			name = "rolled back"
		}
		t.Run(name, func(t *testing.T) {
			f := newPatchFixture(t)
			record := f.request("title", "mine")
			f.save(f.app, record.Clone())

			err := f.app.RunInTransaction(func(tx core.App) error {
				record.Set("title", "")
				f.save(tx, record)
				if abort {
					return errAbort
				}
				return nil
			})
			if (err != nil) != abort {
				t.Fatal(err)
			}
			f.foreign("n = 9")
			if abort {
				f.expect("mine", 9)
			} else {
				f.foreign("title = 'other'")
			}
			f.save(f.app, record)

			if abort {
				f.expect("", 9)
			} else {
				f.expect("other", 9)
			}
		})
	}
}

func TestRecordChangeTakenBackByCopy(t *testing.T) {
	for name, copyBefore := range map[string]bool{"copied before the save": true, "copied after the save": false} {
		t.Run(name, func(t *testing.T) {
			f := newPatchFixture(t)
			record := f.request("title", "mine")
			var clone *core.Record
			if copyBefore {
				clone = record.Clone()
			}
			f.save(f.app, record)
			if !copyBefore {
				clone = record.Clone()
			}

			clone.Set("title", "")
			f.save(f.app, clone)
			f.expect("", 5)

			f.save(f.app, record) // its change is stored already
			f.expect("", 5)
		})
	}
}

func TestRecordChangeSwitchedTwice(t *testing.T) {
	f := newTypedFixture(t)
	record := f.find()
	core.ArmRecordWrite(record)
	record.Set("bool", true)
	record.Set("bool", false)
	f.change(f.app, "bool = true")

	f.save(f.app, record)

	if !f.find().GetBool("bool") {
		t.Fatal("expected the value of the other writer")
	}
}

func TestRecordChangeToTheLoadedValue(t *testing.T) {
	f := newPatchFixture(t)
	record := f.request("title", "")
	f.foreign("title = 'other'")

	f.save(f.app, record)

	f.expect("other", 5)
}

// jsonRequest returns a request record with a stored json value.
func (f *typedFixture) jsonRequest() *core.Record {
	f.t.Helper()
	f.change(f.app, `json = '{"a": 1}'`)
	record := f.find()
	core.ArmRecordWrite(record)
	return record
}

// changeInPlace replaces the digit of the json value without a setter.
func changeInPlace(t *testing.T, record *core.Record) {
	t.Helper()
	raw, ok := record.GetRaw("json").(types.JSONRaw)
	if !ok || bytes.IndexByte(raw, '1') < 0 {
		t.Fatalf("unexpected json %v", record.GetRaw("json"))
	}
	raw[bytes.IndexByte(raw, '1')] = '2'
}

func (f *typedFixture) json() string {
	f.t.Helper()
	return f.find().GetString("json")
}

func TestRecordChangeInPlace(t *testing.T) {
	t.Run("before the copy", func(t *testing.T) {
		f := newTypedFixture(t)
		record := f.jsonRequest()
		changeInPlace(t, record)
		clone := record.Clone()
		f.save(f.app, record)
		if got := f.json(); got != `{"a": 2}` {
			t.Fatalf("expected the changed json, got %s", got)
		}

		f.change(f.app, `json = '{"b": 3}'`)
		f.save(f.app, clone)

		if got := f.json(); got != `{"b": 3}` {
			t.Fatalf("expected the change to be stored once, got %s", got)
		}
	})

	t.Run("after the copy", func(t *testing.T) {
		f := newTypedFixture(t)
		record := f.jsonRequest()
		_ = record.Clone()
		changeInPlace(t, record)

		f.save(f.app, record)

		if got := f.json(); got != `{"a": 2}` {
			t.Fatalf("expected the changed json, got %s", got)
		}
	})

	t.Run("after a save", func(t *testing.T) {
		f := newTypedFixture(t)
		record := f.jsonRequest()
		f.save(f.app, record)
		changeInPlace(t, record)

		f.save(f.app, record)

		if got := f.json(); got != `{"a": 2}` {
			t.Fatalf("expected the changed json, got %s", got)
		}
	})
}
