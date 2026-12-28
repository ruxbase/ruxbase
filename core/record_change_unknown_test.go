package core_test

// ruxbase: the save after a commit with an unknown result decides on the stored
// row, see record_change.go

import (
	"testing"

	"ganigeorgiev.com/pocketbase/dbx"
	"github.com/AbdullahZaher/ruxbase/core"
)

func TestRecordChangeAfterLostReply(t *testing.T) {
	for _, s := range []struct {
		name, reply string
		inTx        bool
	}{
		{"single statement", "UPDATE 1\x00", false},
		{"transaction", "COMMIT\x00", true},
	} {
		t.Run(s.name, func(t *testing.T) {
			app, proxy, collection := newOutcomeApp(t)
			record := core.NewRecord(collection)
			record.Set("title", "a")
			if err := app.Save(record); err != nil {
				t.Fatal(err)
			}
			record, err := app.FindRecordById(collection, record.Id)
			if err != nil {
				t.Fatal(err)
			}
			core.ArmRecordWrite(record)
			record.Set("title", "mine")

			proxy.DropOnReply("", s.reply)
			if s.inTx {
				err = app.RunInTransaction(func(tx core.App) error { return tx.Save(record) })
			} else {
				err = app.Save(record)
			}
			if err == nil || !proxy.Dropped() {
				t.Fatalf("expected a lost reply, got %v", err)
			}
			_, err = app.DB().NewQuery("UPDATE outcome SET title='other' WHERE id={:id} AND title='mine'").
				Bind(dbx.Params{"id": record.Id}).Execute()
			if err != nil {
				t.Fatal(err)
			}

			if err := app.Save(record); err != nil {
				t.Fatal(err)
			}

			var title string
			err = app.DB().NewQuery("SELECT title FROM outcome WHERE id={:id}").
				Bind(dbx.Params{"id": record.Id}).Row(&title)
			if err != nil || title != "other" {
				t.Fatalf("expected the change to be stored once, got %q (%v)", title, err)
			}
		})
	}
}

func TestRecordChangeAfterFailedUnknownCommit(t *testing.T) {
	for _, inTx := range []bool{false, true} {
		name := "single statement"
		if inTx {
			name = "transaction"
		}
		t.Run(name, func(t *testing.T) {
			f := newPatchFixture(t)
			record := f.request("title", "mine")
			exec := func(queries ...string) {
				t.Helper()
				for _, query := range queries {
					_, err := f.app.DB().NewQuery(query).Execute()
					f.must(err)
				}
			}
			exec(
				`CREATE FUNCTION test_commit_fail() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN
				RAISE EXCEPTION 'test' USING ERRCODE = '40003'; END $$`,
				`CREATE CONSTRAINT TRIGGER test_commit_fail AFTER UPDATE ON patched
				DEFERRABLE INITIALLY DEFERRED FOR EACH ROW EXECUTE FUNCTION test_commit_fail()`,
			)
			var err error
			if inTx {
				err = f.app.RunInTransaction(func(tx core.App) error { return tx.Save(record) })
			} else {
				err = f.app.Save(record)
			}
			if err == nil {
				t.Fatal("expected the commit to fail")
			}
			exec("DROP TRIGGER test_commit_fail ON patched")
			f.foreign("n = 9")

			f.save(f.app, record)

			f.expect("mine", 9)
		})
	}
}
