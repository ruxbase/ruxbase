package core_test

// ruxbase: whether a write with an unknown result is stored is asked about the
// write, so every copy answers it with the value that the writer knew.

import (
	"fmt"
	"slices"
	"testing"

	"github.com/AbdullahZaher/ruxbase/core"
)

// lostCommit saves the record with a commit that fails with an unknown result.
func (f *patchFixture) lostCommit(record *core.Record, inTx bool) {
	f.t.Helper()
	exec := func(query string) {
		_, err := f.app.DB().NewQuery(query).Execute()
		f.must(err)
	}
	exec(`CREATE FUNCTION test_commit_fail() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN
		RAISE EXCEPTION 'test' USING ERRCODE = '40003'; END $$`)
	exec(`CREATE CONSTRAINT TRIGGER test_commit_fail AFTER UPDATE ON patched
		DEFERRABLE INITIALLY DEFERRED FOR EACH ROW EXECUTE FUNCTION test_commit_fail()`)
	var err error
	if inTx {
		err = f.app.RunInTransaction(func(tx core.App) error { return tx.Save(record) })
	} else {
		err = f.app.Save(record)
	}
	if err == nil {
		f.t.Fatal("expected the save to fail")
	}
	exec("DROP TRIGGER test_commit_fail ON patched")
	exec("DROP FUNCTION test_commit_fail")
}

// A copy that was taken before the record read newer values is saved after a
// save of the record that wasn't stored. The next one still stores the change.
func TestRecordOlderCopyKeepsLostChange(t *testing.T) {
	changes := map[string]struct {
		set  func(r *core.Record)
		want string
	}{
		"text":   {func(r *core.Record) { r.Set("title", "mine") }, "mine 50 [b]"},
		"number": {func(r *core.Record) { r.Set("n", 100) }, "other 100 [b]"},
		"select": {func(r *core.Record) { r.Set("tags", []string{"a"}) }, "other 50 [a]"},
		"number with a modifier": {
			func(r *core.Record) { r.Set("n", 100); r.Set("n+", 1) }, "other 101 [b]",
		},
		"select with a modifier": {
			func(r *core.Record) { r.Set("tags", []string{"a"}); r.Set("tags+", "c") }, "other 50 [a c]",
		},
	}
	for name, s := range changes {
		for _, inTx := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s, in tx %v", name, inTx), func(t *testing.T) {
				f := newPatchFixture(t)
				record := f.find()
				core.ArmRecordWrite(record)
				older := record.Clone()
				f.foreign(`title = 'other', n = 50, tags = '["b"]'`)
				f.save(f.app, record) // reads the values
				s.set(record)
				f.lostCommit(record, inTx)

				f.save(f.app, older)
				f.save(f.app, record)

				stored := f.find()
				tags := stored.GetStringSlice("tags")
				slices.Sort(tags)
				got := fmt.Sprintf("%s %d %v", stored.GetString("title"), stored.GetInt("n"), tags)
				if got != s.want {
					t.Fatalf("expected %q, got %q", s.want, got)
				}
			})
		}
	}
}

// A scoped-role save that selects only another column must not mistake the
// unselected zero value for a stored unknown-outcome write.
func TestRecordScopedSaveDoesNotSettleUnselectedUnknownColumn(t *testing.T) {
	f := newPatchFixture(t)
	for _, q := range []string{
		`ALTER TABLE patched DISABLE ROW LEVEL SECURITY`,
		`GRANT SELECT, UPDATE ON patched TO ` + core.RLSAuthenticatedRole,
	} {
		_, err := f.app.NonconcurrentDB().NewQuery(q).Execute()
		f.must(err)
	}
	f.foreign(`title = 'other', n = 50`)

	record := f.find()
	core.ArmRecordWrite(record)
	scoped := record.Clone()

	record.Set("title", "mine")
	f.lostCommit(record, false)

	scoped.Set("n", 77)
	err := core.RunInScopedTransaction(f.app, core.TransactionScope{Role: core.RLSAuthenticatedRole}, func(tx core.App) error {
		return tx.Save(scoped)
	})
	f.must(err)

	mid := f.find()
	if got := fmt.Sprintf("%s %d", mid.GetString("title"), mid.GetInt("n")); got != "other 77" {
		t.Fatalf("after scoped save expected %q, got %q", "other 77", got)
	}

	f.save(f.app, record)

	stored := f.find()
	if got := fmt.Sprintf("%s %d", stored.GetString("title"), stored.GetInt("n")); got != "mine 77" {
		t.Fatalf("after retry save expected %q, got %q", "mine 77", got)
	}
}
