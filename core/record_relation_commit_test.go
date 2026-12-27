package core_test

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/AbdullahZaher/ruxbase/core"
	"github.com/AbdullahZaher/ruxbase/tests"
	"github.com/AbdullahZaher/ruxbase/tools/filesystem"
	"github.com/AbdullahZaher/ruxbase/tools/types"
)

// ruxbase: the check of the references right before the commit

// A scoped role can lack the privilege to lock the related records.
func TestRelationCommitScopedRole(t *testing.T) {
	f := newOrphanFixture(t)
	parents := f.collection("parents")
	children := f.collection("children", orphanRel{name: "rel", to: parents, cascade: true})
	parents.ListRule, parents.ViewRule = types.Pointer(""), types.Pointer("")
	f.must(f.app.Save(parents))
	children.ListRule, children.ViewRule = types.Pointer(""), types.Pointer("")
	children.CreateRule, children.UpdateRule, children.DeleteRule = types.Pointer(""), types.Pointer(""), types.Pointer("")
	f.must(f.app.Save(children))
	parent := f.record(parents)

	scope := core.TransactionScope{Role: core.RLSAnonRole}
	var role string
	f.must(f.app.RunInScopedTransaction(scope, func(txApp core.App) error {
		if err := txApp.Save(f.unsaved(children, "rel", parent)); err != nil {
			return err
		}
		return txApp.DB().NewQuery("SELECT current_setting('role')").Row(&role)
	}))
	if role != core.RLSAnonRole {
		t.Fatalf("unexpected role %q", role)
	}

	// the cascade of a scoped delete
	parents.DeleteRule = types.Pointer("")
	f.must(f.app.Save(parents))
	f.must(f.app.RunInScopedTransaction(scope, func(txApp core.App) error {
		record, err := txApp.FindRecordById(parents.Name, parent.Id)
		if err != nil {
			return err
		}
		return txApp.Delete(record)
	}))
	f.checkNoOrphans(children)
}

func TestRelationCommitDifferentCollections(t *testing.T) {
	f := newOrphanFixture(t)
	a, b, c := f.collection("a"), f.collection("b"), f.collection("c")
	children := f.collection("children",
		orphanRel{name: "a", to: a}, orphanRel{name: "b", to: b, multiple: true}, orphanRel{name: "c", to: c})
	ra, rb, rc := f.record(a), f.record(b), f.record(c)

	f.must(f.app.Save(f.unsaved(children, "a", ra, "b", rb, "c", rc)))

	write := f.unsaved(children, "a", ra, "b", rb, "c", rc)
	deleteErr, writeErr := f.during(
		func(txApp core.App) error { return txApp.Delete(f.find(rb)) },
		func() error { return f.app.Save(write) },
		f.validated(children), false,
	)
	f.must(deleteErr)
	f.checkNoOrphans(children)
	if writeErr == nil || !strings.HasPrefix(writeErr.Error(), "b: ") || strings.Contains(writeErr.Error(), "; ") {
		t.Fatalf("expected only the error of b, got %v", writeErr)
	}
}

func TestRelationCommitManyReferences(t *testing.T) {
	const total = 1100
	f := newOrphanFixture(t)
	parents := f.collection("parents")
	children := f.collection("children", orphanRel{name: "rel", to: parents})

	records := make([]*core.Record, total)
	f.must(f.app.RunInTransaction(func(txApp core.App) error {
		for i := range records {
			records[i] = f.unsaved(parents)
			if err := txApp.Save(records[i]); err != nil {
				return err
			}
		}
		return nil
	}))

	save := func() error {
		return f.app.RunInTransaction(func(txApp core.App) error {
			for _, p := range records {
				if err := txApp.Save(f.unsaved(children, "rel", p)); err != nil {
					return err
				}
			}
			return nil
		})
	}
	f.must(save())

	last := records[total-1]
	deleteErr, writeErr := f.during(
		func(txApp core.App) error { return txApp.Delete(f.find(last)) },
		save, f.validated(children), false,
	)
	f.must(deleteErr)
	f.checkNoOrphans(children)
	if writeErr == nil {
		t.Fatal("expected the transaction to be rejected")
	}
}

// A rejected commit removes the uploaded files and runs no success hooks.
func TestRelationCommitRejectedCleanup(t *testing.T) {
	for _, inTx := range []bool{false, true} {
		t.Run(fmt.Sprintf("tx=%v", inTx), func(t *testing.T) {
			f := newOrphanFixture(t)
			parents := f.collection("parents")
			children := f.collection("children", orphanRel{name: "rel", to: parents})
			children.Fields.Add(&core.FileField{Name: "file", MaxSelect: 1})
			f.must(f.app.Save(children))
			parent := f.record(parents)

			file, err := filesystem.NewFileFromBytes([]byte("test"), "a.txt")
			f.must(err)
			write := f.unsaved(children, "rel", parent)
			write.Set("file", file)

			success, failed := 0, 0
			f.app.OnRecordAfterCreateSuccess(children.Name).BindFunc(func(e *core.RecordEvent) error {
				success++
				return e.Next()
			})
			f.app.OnRecordAfterCreateError(children.Name).BindFunc(func(e *core.RecordErrorEvent) error {
				failed++
				return e.Next()
			})

			deleteErr, writeErr := f.during(
				func(txApp core.App) error { return txApp.Delete(f.find(parent)) },
				func() error {
					if inTx {
						return f.app.RunInTransaction(func(txApp core.App) error { return txApp.Save(write) })
					}
					return f.app.Save(write)
				},
				f.validated(children), false,
			)
			f.must(deleteErr)
			if writeErr == nil {
				t.Fatal("expected the write to be rejected")
			}
			if success != 0 || failed != 1 {
				t.Fatalf("unexpected hooks: success %d, error %d", success, failed)
			}

			fsys, err := f.app.NewFilesystem()
			f.must(err)
			defer func() { _ = fsys.Close() }()
			files, err := fsys.List(children.Id + "/")
			f.must(err)
			if len(files) != 0 {
				t.Fatalf("expected no files, got %d", len(files))
			}
		})
	}
}

// A custom AFTER trigger can wait, so it must not run while the related record is locked.
func TestRelationCommitCustomAfterTrigger(t *testing.T) {
	f := newOrphanFixture(t)
	parents := f.collection("parents")
	children := f.collection("children", orphanRel{name: "rel", to: parents})
	counters := f.collection("counters")
	counter, parent := f.record(counters), f.record(parents)

	for _, query := range []string{
		`CREATE FUNCTION count_child() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN
			PERFORM pg_sleep(0.3); UPDATE counters SET n = n + 1; RETURN NULL; END $$`,
		"CREATE TRIGGER count_child AFTER INSERT ON children FOR EACH ROW EXECUTE FUNCTION count_child()",
	} {
		_, err := f.app.DB().NewQuery(query).Execute()
		f.must(err)
	}

	var writeResult <-chan error
	err := f.app.RunInTransaction(func(txApp core.App) error {
		c, err := txApp.FindRecordById(counters, counter.Id)
		if err != nil {
			return err
		}
		c.Set("title", "locked")
		if err := txApp.Save(c); err != nil {
			return err
		}
		done := make(chan error, 1)
		writeResult = done
		go func() { done <- f.app.Save(f.unsaved(children, "rel", parent)) }()
		time.Sleep(100 * time.Millisecond) // the trigger of the write sleeps
		return txApp.Delete(f.find(parent))
	})
	if err != nil {
		t.Errorf("the delete failed: %v", err)
	}
	_ = f.await(writeResult)
	f.checkNoOrphans(children)
}

// The collections of a reference can change later in the same transaction.
func TestRelationCommitSchemaChangeInTransaction(t *testing.T) {
	f := newOrphanFixture(t)
	parents := f.collection("parents")
	children := f.collection("children", orphanRel{name: "rel", to: parents})
	others := f.collection("others", orphanRel{name: "rel", to: parents})
	parent := f.record(parents)

	f.must(f.app.RunInTransaction(func(txApp core.App) error {
		if err := txApp.Save(f.unsaved(children, "rel", parent)); err != nil {
			return err
		}
		if err := txApp.Save(f.unsaved(others, "rel", parent)); err != nil {
			return err
		}
		for _, name := range []string{"children", "others"} {
			c, err := txApp.FindCollectionByNameOrId(name)
			if err != nil {
				return err
			}
			c.Fields.RemoveByName("rel")
			if err := txApp.Save(c); err != nil {
				return err
			}
		}
		if err := txApp.Delete(others); err != nil {
			return err
		}
		c, err := txApp.FindCollectionByNameOrId("parents")
		if err != nil {
			return err
		}
		return txApp.Delete(c)
	}))
}

// Many writers that wait for a delete must end, also with a tiny pool.
func TestRelationCommitSmallPool(t *testing.T) {
	for _, conns := range []int{1, 2} {
		t.Run(fmt.Sprintf("conns=%d", conns), func(t *testing.T) {
			app, err := tests.NewTestAppWithConfig(core.BaseAppConfig{DataMaxOpenConns: conns, DataMaxIdleConns: conns, EncryptionEnv: "pb_test_env"})
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(app.Cleanup)
			f := &orphanFixture{t: t, app: app}
			parents := f.collection("parents")
			children := f.collection("children", orphanRel{name: "rel", to: parents, cascade: true})
			parent := f.record(parents)

			const total = 40
			results := make(chan error, total)
			// the writers start while the delete is open and holds its connection
			f.app.OnRecordDeleteExecute(parents.Name).BindFunc(func(e *core.RecordEvent) error {
				if err := e.Next(); err != nil {
					return err
				}
				for i := range total {
					write := f.unsaved(children, "rel", e.Record)
					go func() {
						if i%2 == 0 {
							results <- f.app.Save(write)
							return
						}
						results <- f.app.RunInTransaction(func(txApp core.App) error { return txApp.Save(write) })
					}()
				}
				time.Sleep(1500 * time.Millisecond)
				return nil
			})

			deleted := make(chan error, 1)
			go func() { deleted <- f.app.Delete(f.find(parent)) }()
			f.must(f.await(deleted))
			for range total {
				if err := f.await(results); err == nil {
					t.Error("expected the write to be rejected")
				}
			}
			f.checkNoOrphans(children)
		})
	}
}

// Writes without locks on the parent give way to a delete and report it.
func TestRelationCommitGivesUp(t *testing.T) {
	f := newOrphanFixture(t)
	parents := f.collection("parents")
	children := f.collection("children", orphanRel{name: "rel", to: parents})
	parent := f.record(parents)

	for _, inTx := range []bool{false, true} {
		write := f.unsaved(children, "rel", parent)
		var took time.Duration
		var writeErr error
		f.must(f.app.RunInTransaction(func(txApp core.App) error {
			var id string
			err := txApp.DB().NewQuery("SELECT id FROM parents FOR UPDATE").Row(&id)
			if err != nil {
				return err
			}
			start := time.Now()
			done := make(chan error, 1)
			go func() {
				if inTx {
					done <- f.app.RunInTransaction(func(tx core.App) error { return tx.Save(write) })
				} else {
					done <- f.app.Save(write)
				}
			}()
			writeErr = f.await(done)
			took = time.Since(start)
			return nil
		}))
		minimum := 3 * time.Second
		if inTx {
			minimum = time.Second
		}
		if writeErr == nil || took < minimum || took > minimum+2*time.Second {
			t.Errorf("tx=%v: unexpected result after %v: %v", inTx, took, writeErr)
		}
	}
	if total, err := f.app.CountRecords(children); err != nil || total != 0 {
		t.Errorf("expected no stored records, got %d (%v)", total, err)
	}
}
