package core_test

// ruxbase: a modifier of a save with an unknown result isn't stored by a later
// save, see record_modifier_unknown.go

import (
	"fmt"
	"strings"
	"testing"

	"ganigeorgiev.com/pocketbase/dbx"
	"github.com/AbdullahZaher/ruxbase/core"
	"github.com/AbdullahZaher/ruxbase/internal/dbproxy"
)

type unknownFixture struct {
	*patchFixture
	proxy *dbproxy.Proxy
	// fail runs save, whose result is unknown
	fail func(inTx bool, record *core.Record)
}

// newUnknownFixture returns a fixture whose first failed save is stored (the
// reply is lost) or not stored (the commit fails).
func newUnknownFixture(t *testing.T, stored bool) *unknownFixture {
	t.Helper()
	app, proxy, collection := newOutcomeApp(t)
	collection.Fields.Add(
		&core.NumberField{Name: "n"},
		&core.FileField{Name: "files", MaxSelect: 5, MaxSize: 1 << 20},
	)
	if err := app.Save(collection); err != nil {
		t.Fatal(err)
	}
	record := core.NewRecord(collection)
	record.Set("n", 5)
	if err := app.Save(record); err != nil {
		t.Fatal(err)
	}
	f := &unknownFixture{patchFixture: &patchFixture{t: t, app: app, collection: collection, id: record.Id}, proxy: proxy}
	f.fail = func(inTx bool, record *core.Record) {
		t.Helper()
		if stored {
			reply := "UPDATE 1\x00"
			if inTx {
				reply = "COMMIT\x00"
			}
			proxy.DropOnReply("", reply)
		} else {
			f.exec(
				`CREATE FUNCTION test_commit_fail() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN
				RAISE EXCEPTION 'test' USING ERRCODE = '40003'; END $$`,
				`CREATE CONSTRAINT TRIGGER test_commit_fail AFTER UPDATE ON outcome
				DEFERRABLE INITIALLY DEFERRED FOR EACH ROW EXECUTE FUNCTION test_commit_fail()`,
			)
		}
		var err error
		if inTx {
			err = app.RunInTransaction(func(tx core.App) error { return tx.Save(record) })
		} else {
			err = app.Save(record)
		}
		if err == nil {
			t.Fatal("expected the save to fail")
		}
		if !stored {
			f.exec("DROP TRIGGER test_commit_fail ON outcome", "DROP FUNCTION test_commit_fail")
		}
		// the server can still be completing the write, which holds the row
		f.exec("SELECT id FROM outcome FOR UPDATE")
	}

	return f
}

func (f *unknownFixture) exec(queries ...string) {
	f.t.Helper()
	for _, query := range queries {
		_, err := f.app.DB().NewQuery(query).Execute()
		f.must(err)
	}
}

func (f *unknownFixture) n() int {
	f.t.Helper()
	var n int
	f.must(f.app.DB().NewQuery("SELECT n FROM outcome WHERE id={:id}").Bind(dbx.Params{"id": f.id}).Row(&n))
	return n
}

// refused saves the record, which must fail without writing anything.
func (f *unknownFixture) refused(record *core.Record) {
	f.t.Helper()
	before := f.n()
	for range 2 {
		err := f.app.Save(record)
		if err == nil || !strings.Contains(err.Error(), "reload the record") {
			f.t.Fatalf("expected the save to be refused, got %v", err)
		}
		err = f.app.RunInTransaction(func(tx core.App) error { return tx.Save(record) })
		if err == nil {
			f.t.Fatal("expected the save in a transaction to be refused")
		}
	}
	if n := f.n(); n != before {
		f.t.Fatalf("expected nothing to be written, got n %d after %d", n, before)
	}
}

var unknownCases = map[string]struct {
	stored, inTx bool
	n            int // after the failed save
}{
	"stored":                      {true, false, 6},
	"stored in a transaction":     {true, true, 6},
	"not stored":                  {false, false, 5},
	"not stored in a transaction": {false, true, 5},
}

func TestRecordModifierAfterUnknownOutcome(t *testing.T) {
	for name, s := range unknownCases {
		t.Run(name, func(t *testing.T) {
			f := newUnknownFixture(t, s.stored)
			record := f.patched(increment(1))
			f.fail(s.inTx, record)
			if n := f.n(); n != s.n {
				t.Fatalf("expected n %d, got %d", s.n, n)
			}

			f.refused(record)
			f.refused(record.Clone())
			f.refused(record.Fresh())

			// another value drops the operation
			record.Set("n", 20)
			f.save(f.app, record)
			reloaded := f.find()
			core.ArmRecordWrite(reloaded)
			reloaded.Set("n+", 1)
			f.save(f.app, reloaded)
			if n := f.n(); n != 21 {
				t.Fatalf("expected n 21, got %d", n)
			}
		})
	}
}

func TestRecordModifierReloadedAfterUnknownOutcome(t *testing.T) {
	f := newUnknownFixture(t, true)
	record := f.patched(increment(1))
	f.fail(false, record)

	f.must(f.app.RecordQuery(f.collection).AndWhere(dbx.HashExp{"id": f.id}).One(record))
	core.ArmRecordWrite(record)
	record.Set("n+", 1)
	f.save(f.app, record)

	if n := f.n(); n != 7 {
		t.Fatalf("expected n 7, got %d", n)
	}
}

// the modifier of a hook
func TestRecordHookModifierAfterUnknownOutcome(t *testing.T) {
	f := newUnknownFixture(t, true)
	record := f.find()
	core.ArmRecordWrite(record)
	record.Set("n+", 1)

	f.fail(false, record)

	f.refused(record)
}

// with copies the transaction of the write was read, which tells the result
func TestRecordSharedModifierAfterUnknownOutcome(t *testing.T) {
	for _, stored := range []bool{true, false} {
		name := "not stored"
		if stored {
			name = "stored"
		}
		t.Run(name, func(t *testing.T) {
			f := newUnknownFixture(t, stored)
			record := f.patched(increment(1))
			clone := record.Clone()

			f.fail(true, record)
			f.save(f.app, record)
			f.save(f.app, clone)

			if n := f.n(); n != 6 {
				t.Fatalf("expected n 6, got %d", n)
			}
		})
	}
}

func TestRecordFileModifierAfterUnknownOutcome(t *testing.T) {
	for name, s := range unknownCases {
		t.Run(name, func(t *testing.T) {
			f := newUnknownFixture(t, s.stored)
			file := patchFile(t, "added")
			record := f.patched(core.RecordPatchOp{Key: "files+", Value: file})

			f.fail(s.inTx, record)
			kept := f.exists(record, file.Name)
			f.refused(record)

			if kept != f.exists(record, file.Name) || (s.stored && !kept) {
				t.Fatalf("expected the refused save to leave the file, kept %v", kept)
			}
		})
	}
}

// The plain value under a modifier is taken as stored after a save with an
// unknown result, if the row no longer has the loaded one.
func TestRecordPlainValueUnderModifierWithUnknownResult(t *testing.T) {
	f := newUnknownFixture(t, true)
	record := f.find()
	core.ArmRecordWrite(record)
	record.Set("n", 100)
	record.Set("n+", 1)
	f.fail(false, record)

	f.exec("UPDATE outcome SET n = n + 1000")
	record.Set("n+", 1)
	f.must(f.app.Save(record))

	if n := f.n(); n != 1102 {
		t.Fatalf("expected 1102, got %d", n)
	}
}

// Once a save has found the write with an unknown result stored, the modifiers
// that were written with its plain value are stored too, for every later save.
func TestRecordModifiersOfFoundWriteAreStored(t *testing.T) {
	for _, inTx := range []bool{false, true} {
		for _, foreign := range []bool{false, true} {
			t.Run(fmt.Sprintf("in tx %v, foreign %v", inTx, foreign), func(t *testing.T) {
				f := newUnknownFixture(t, true)
				record := f.find()
				core.ArmRecordWrite(record)
				record.Set("n", 100)
				record.Set("n+", 1)
				f.fail(inTx, record)
				want := 102
				if foreign {
					f.exec("UPDATE outcome SET n = n + 1000")
					want += 1000
				}

				f.must(f.app.Save(record))
				record.Set("n+", 1)
				f.must(f.app.Save(record))

				if n := f.n(); n != want {
					t.Fatalf("expected %d, got %d", want, n)
				}
			})
		}
	}
}

// The same in the transaction of the save that finds the write.
func TestRecordModifiersOfFoundWriteInTransaction(t *testing.T) {
	f := newUnknownFixture(t, true)
	record := f.find()
	core.ArmRecordWrite(record)
	record.Set("n", 100)
	record.Set("n+", 1)
	f.fail(false, record)

	f.must(f.app.RunInTransaction(func(tx core.App) error {
		if err := tx.Save(record); err != nil {
			return err
		}
		record.Set("n+", 1)
		return tx.Save(record)
	}))

	if n := f.n(); n != 102 {
		t.Fatalf("expected 102, got %d", n)
	}
}

// Once a save of the record has found the write stored, its copies don't write
// the value again, also if the row has the known value again.
func TestRecordFoundWriteIsStoredForCopies(t *testing.T) {
	f := newUnknownFixture(t, true)
	record := f.find()
	core.ArmRecordWrite(record)
	record.Set("n", 100)
	f.fail(false, record)
	clone := record.Clone()

	f.must(f.app.Save(record))
	f.exec("UPDATE outcome SET n = 5")
	f.must(f.app.Save(clone))

	if n := f.n(); n != 5 {
		t.Fatalf("expected 5, got %d", n)
	}
}

// The plain value under a modifier can be found stored only on the locked row.
// The modifier is then applied to the row, so a save must not store it again if
// its earlier write has an unknown result.
func TestRecordModifierRefusedOnLockedRow(t *testing.T) {
	f := newUnknownFixture(t, false)
	record := f.find()
	core.ArmRecordWrite(record)
	record.Set("n", 100)
	f.fail(false, record) // not stored
	f.exec("UPDATE outcome SET n = n + 1000")

	record.Set("n+", 1)
	f.proxy.DropOnReply("", "COMMIT\x00")
	if err := f.app.Save(record); err == nil {
		t.Fatal("expected the save to fail")
	}
	f.exec("SELECT id FROM outcome FOR UPDATE")
	if n := f.n(); n != 1006 {
		t.Fatalf("expected the modifier to be stored, got %d", n)
	}

	f.refused(record)
}
