package apis_test

import (
	"errors"
	"fmt"
	"slices"
	"sync"
	"testing"
	"time"

	"ganigeorgiev.com/pocketbase/dbx"
	"github.com/AbdullahZaher/ruxbase/core"
)

// patched returns a loaded record with n+1, as an update request prepares it.
func (env *armEnv) patched() *core.Record {
	env.t.Helper()
	r, err := env.app.FindRecordById("armed", env.id)
	if err != nil {
		env.t.Fatal(err)
	}
	r.Set("n+", 1)
	core.BindRecordPatch(r, nil, []core.RecordPatchOp{{Key: "n+", Value: 1}}, nil)
	return r
}

func (env *armEnv) sql(statement string) {
	env.t.Helper()
	if _, err := env.app.DB().NewQuery(statement).Execute(); err != nil {
		env.t.Fatal(err)
	}
}

func (env *armEnv) expect(n int) {
	env.t.Helper()
	r, err := env.app.FindRecordById("armed", env.id)
	if err != nil {
		env.t.Fatal(err)
	}
	if v := r.GetInt("n"); v != n {
		env.t.Errorf("stored n=%d, want %d", v, n)
	}
}

var errRollback = errors.New("rollback")

func (env *armEnv) save(record core.Model, inTx bool) {
	env.t.Helper()
	var err error
	if inTx {
		err = env.app.RunInTransaction(func(txApp core.App) error { return txApp.Save(record) })
	} else {
		err = env.app.Save(record)
	}
	if err != nil {
		env.t.Fatal(err)
	}
}

func (env *armEnv) rolledBackSave(record core.Model) {
	env.t.Helper()
	err := env.app.RunInTransaction(func(txApp core.App) error {
		if err := txApp.Save(record); err != nil {
			return err
		}
		return errRollback
	})
	if !errors.Is(err, errRollback) {
		env.t.Fatal(err)
	}
}

// waitForLockWaiter returns when a statement of the database waits for a lock.
func (env *armEnv) waitForLockWaiter() {
	env.t.Helper()
	for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(time.Millisecond) {
		var waiting int
		err := env.app.DB().NewQuery("SELECT count(*) FROM pg_stat_activity " +
			"WHERE datname = current_database() AND wait_event_type = 'Lock'").Row(&waiting)
		if err != nil {
			env.t.Fatal(err)
		}
		if waiting > 0 {
			return
		}
		if time.Now().After(deadline) {
			env.t.Fatal("no statement waits for a lock")
		}
	}
}

// pair returns the original and the clone of a record with n+1, in the save order.
func (env *armEnv) pair(cloneFirst bool) (*core.Record, *core.Record) {
	original := env.patched()
	clone := original.Clone()
	if cloneFirst {
		return clone, original
	}
	return original, clone
}

// One increment of a record and its clone is applied once, in every order.
func TestRecordCloneIncrementOnce(t *testing.T) {
	for i := range 8 {
		cloneFirst, firstTx, secondTx := i&1 > 0, i&2 > 0, i&4 > 0
		t.Run(fmt.Sprintf("cloneFirst=%v tx=%v,%v", cloneFirst, firstTx, secondTx), func(t *testing.T) {
			env := newArmEnv(t)
			first, second := env.pair(cloneFirst)
			env.save(first, firstTx)
			env.save(second, secondTx)
			env.expect(6)
		})
	}
}

// The other save runs after the claim of the armed write and before its
// statement: it is made in the transaction whose row lock the armed write
// waits for.
func TestRecordCloneSavedBeforeClaimedWrite(t *testing.T) {
	for _, cloneClaims := range []bool{false, true} {
		t.Run(fmt.Sprintf("cloneClaims=%v", cloneClaims), func(t *testing.T) {
			env := newArmEnv(t)
			claimant, other := env.pair(cloneClaims)
			done := make(chan error, 1)
			err := env.app.RunInTransaction(func(txApp core.App) error {
				if _, err := txApp.DB().NewQuery("SELECT id FROM armed FOR UPDATE").Execute(); err != nil {
					return err
				}
				go func() { done <- env.app.Save(claimant) }()
				env.waitForLockWaiter()
				return txApp.Save(other)
			})
			if err := errors.Join(err, <-done); err != nil {
				t.Fatal(err)
			}
			env.expect(6)
		})
	}
}

// The second save waits for the row lock of the first one, which then commits
// or rolls back.
func TestRecordCloneSavesOverlap(t *testing.T) {
	for i := range 4 {
		cloneFirst, rollback := i&1 > 0, i&2 > 0
		t.Run(fmt.Sprintf("cloneFirst=%v rollback=%v", cloneFirst, rollback), func(t *testing.T) {
			env := newArmEnv(t)
			first, second := env.pair(cloneFirst)
			done := make(chan error, 1)
			err := env.app.RunInTransaction(func(txApp core.App) error {
				if err := txApp.Save(first); err != nil {
					return err
				}
				go func() { done <- env.app.Save(second) }()
				env.waitForLockWaiter()
				if rollback {
					return errRollback
				}
				return nil
			})
			if err != nil && !errors.Is(err, errRollback) {
				t.Fatal(err)
			}
			if err := <-done; err != nil {
				t.Fatal(err)
			}
			env.expect(6)
		})
	}
}

func TestRecordCloneRolledBackSaves(t *testing.T) {
	env := newArmEnv(t)
	first, second := env.pair(false)
	env.rolledBackSave(first)
	env.rolledBackSave(second)
	env.expect(5)

	// the same instances apply it after their rolled back saves, once
	env.save(second, false)
	env.sql("UPDATE armed SET n=n+1")
	env.save(first, false)
	env.expect(7)
}

// The transactions of a scoped role store the increment once too.
func TestRecordCloneSavedByScopedRole(t *testing.T) {
	for _, cloneFirst := range []bool{false, true} {
		env := newArmEnv(t)
		env.sql("GRANT ALL ON armed TO " + core.RLSAnonRole)
		env.sql("DROP POLICY IF EXISTS scoped ON armed")
		env.sql("CREATE POLICY scoped ON armed USING (true) WITH CHECK (true)")
		tenant, err := env.app.CreateTenant("Clones", "clones")
		if err != nil {
			t.Fatal(err)
		}
		scope := core.TransactionScope{Role: core.RLSAnonRole, TenantID: tenant.Id}
		first, second := env.pair(cloneFirst)
		for _, r := range []*core.Record{first, second} {
			if err := core.RunInScopedTransaction(env.app, scope, func(tx core.App) error { return tx.Save(r) }); err != nil {
				t.Fatal(err)
			}
			env.sql("UPDATE armed SET n=n+1")
		}
		env.expect(8)
	}
}

// The increments of others are kept.
func TestRecordCloneKeepsIndependentIncrements(t *testing.T) {
	const increment = "UPDATE armed SET n=n+1"
	for i := range 4 {
		cloneFirst, inTx := i&1 > 0, i&2 > 0
		t.Run(fmt.Sprintf("cloneFirst=%v tx=%v", cloneFirst, inTx), func(t *testing.T) {
			env := newArmEnv(t)
			first, second := env.pair(cloneFirst)
			env.sql(increment)
			env.save(first, inTx)
			env.sql(increment)
			env.save(second, inTx)
			env.sql(increment)
			env.expect(9)
		})
		t.Run(fmt.Sprintf("decrement cloneFirst=%v tx=%v", cloneFirst, inTx), func(t *testing.T) {
			env := newArmEnv(t)
			first, second := env.pair(cloneFirst)
			env.save(first, inTx)
			env.sql("UPDATE armed SET n=n-1")
			env.save(second, inTx)
			env.expect(5)
		})
		t.Run(fmt.Sprintf("own increment cloneFirst=%v tx=%v", cloneFirst, inTx), func(t *testing.T) {
			env := newArmEnv(t)
			original := env.patched()
			clone := original.Clone()
			clone.Set("n+", 1)
			first, second := original, clone
			if cloneFirst {
				first, second = clone, original
			}
			env.save(first, inTx)
			env.sql(increment)
			env.save(second, inTx)
			env.expect(8)
		})
		t.Run(fmt.Sprintf("increment before the clone cloneFirst=%v tx=%v", cloneFirst, inTx), func(t *testing.T) {
			env := newArmEnv(t)
			original := env.patched()
			original.Set("n+", 1)
			first, second := original, original.Clone()
			if cloneFirst {
				first, second = second, first
			}
			env.save(first, inTx)
			env.save(second, inTx)
			env.expect(7)
		})
		t.Run(fmt.Sprintf("set value cloneFirst=%v tx=%v", cloneFirst, inTx), func(t *testing.T) {
			env := newArmEnv(t)
			original := env.patched()
			clone := original.Clone()
			clone.Set("n", 100)
			env.save(original, inTx)
			env.save(clone, inTx)
			env.expect(100)
		})
	}
	t.Run("two loaded records", func(t *testing.T) {
		env := newArmEnv(t)
		a, b := env.patched(), env.patched()
		ac, bc := a.Clone(), b.Clone()
		for _, r := range []*core.Record{a, bc, b, ac} {
			env.save(r, false)
		}
		env.expect(7)
	})
}

// Copies don't share the password value, which a save changes.
func TestRecordCloneOwnsPasswordValue(t *testing.T) {
	env := newArmEnv(t)
	r, err := env.app.FindAuthRecordByEmail("users", "test@example.com")
	if err != nil {
		t.Fatal(err)
	}
	const plain = "1234567890abc"
	r.SetPassword(plain)

	var wg sync.WaitGroup
	for _, c := range []*core.Record{r.Clone(), r.Fresh()} {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := env.app.Save(c); err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()

	if v := r.GetString("password"); v != plain {
		t.Errorf("the saved copies changed the password value of the record to %q", v)
	}
}

// nested runs fn in a savepoint of txApp and, with rollback, rolls it back.
func (env *armEnv) nested(txApp core.App, rollback bool, fn func(core.App) error) {
	env.t.Helper()
	err := txApp.RunInTransaction(func(inner core.App) error {
		if err := fn(inner); err != nil {
			return err
		}
		if rollback {
			return errRollback
		}
		return nil
	})
	if err != nil && (!rollback || !errors.Is(err, errRollback)) {
		env.t.Error(err)
	}
}

// saveElsewhere saves the record on another connection, which must not wait.
func (env *armEnv) saveElsewhere(record *core.Record) {
	env.t.Helper()
	done := make(chan error, 1)
	go func() { done <- env.app.Save(record) }()
	select {
	case err := <-done:
		if err != nil {
			env.t.Error(err)
		}
	case <-time.After(10 * time.Second):
		env.t.Error("the save waits for the open transaction")
	}
}

// The increment of a rolled back savepoint isn't stored, the one of a released
// savepoint is stored with its transaction.
func TestRecordCloneSavedInSavepoints(t *testing.T) {
	scenarios := map[string]func(env *armEnv, a, b *core.Record) error{
		"rolled back, then in the same transaction": func(env *armEnv, a, b *core.Record) error {
			return env.app.RunInTransaction(func(tx core.App) error {
				env.nested(tx, true, func(sp core.App) error { return sp.Save(a) })
				return tx.Save(b)
			})
		},
		"rolled back, then after the commit": func(env *armEnv, a, b *core.Record) error {
			err := env.app.RunInTransaction(func(tx core.App) error {
				env.nested(tx, true, func(sp core.App) error { return sp.Save(a) })
				return nil
			})
			env.save(b, false)
			return err
		},
		"released in a rolled back savepoint": func(env *armEnv, a, b *core.Record) error {
			return env.app.RunInTransaction(func(tx core.App) error {
				env.nested(tx, true, func(mid core.App) error {
					env.nested(mid, false, func(sp core.App) error { return sp.Save(a) })
					return nil
				})
				return tx.Save(b)
			})
		},
		"released in a rolled back savepoint, then after the commit": func(env *armEnv, a, b *core.Record) error {
			err := env.app.RunInTransaction(func(tx core.App) error {
				env.nested(tx, true, func(mid core.App) error {
					env.nested(mid, false, func(sp core.App) error { return sp.Save(a) })
					return nil
				})
				return nil
			})
			env.save(b, false)
			return err
		},
		"rolled back, then on another connection": func(env *armEnv, a, b *core.Record) error {
			return env.app.RunInTransaction(func(tx core.App) error {
				env.nested(tx, true, func(sp core.App) error { return sp.Save(a) })
				env.saveElsewhere(b)
				return nil
			})
		},
		"released, then in the same transaction": func(env *armEnv, a, b *core.Record) error {
			return env.app.RunInTransaction(func(tx core.App) error {
				env.nested(tx, false, func(sp core.App) error { return sp.Save(a) })
				return tx.Save(b)
			})
		},
		"released, then after the commit": func(env *armEnv, a, b *core.Record) error {
			err := env.app.RunInTransaction(func(tx core.App) error {
				env.nested(tx, false, func(sp core.App) error { return sp.Save(a) })
				return nil
			})
			env.save(b, false)
			return err
		},
		// the statement of the first save fails, the transaction commits
		"failed, then in the same transaction": func(env *armEnv, a, b *core.Record) error {
			env.sql("CREATE SEQUENCE attempts")
			env.sql("CREATE FUNCTION fail_first() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN " +
				"IF nextval('attempts') = 1 THEN RAISE 'failure'; END IF; RETURN NEW; END $$")
			env.sql("CREATE TRIGGER fail_first BEFORE UPDATE ON armed FOR EACH ROW EXECUTE FUNCTION fail_first()")
			return env.app.RunInTransaction(func(tx core.App) error {
				if err := tx.Save(a); err == nil {
					env.t.Error("expected the first save to fail")
				}
				return tx.Save(b)
			})
		},
	}

	for name, scenario := range scenarios {
		for _, cloneFirst := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s cloneFirst=%v", name, cloneFirst), func(t *testing.T) {
				env := newArmEnv(t)
				a, b := env.pair(cloneFirst)
				if err := scenario(env, a, b); err != nil {
					t.Fatal(err)
				}
				env.expect(6)
			})
		}
	}
}

// The answers of pg_xact_status for savepoints, on which the check of the
// stored operations relies.
func TestSavepointTransactionStatus(t *testing.T) {
	env := newArmEnv(t)

	// the transaction id of the savepoint that wrote the row last
	writer := func(app core.App) string {
		var id string
		err := app.DB().NewQuery("SELECT (pg_current_xact_id()::text::bigint - age(xmin))::text FROM armed").Row(&id)
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	status := func(app core.App, id string) string {
		var result string
		err := app.DB().NewQuery("SELECT pg_xact_status({:id}::text::xid8)").Bind(dbx.Params{"id": id}).Row(&result)
		if err != nil {
			t.Fatal(err)
		}
		return result
	}
	update := func(app core.App) error {
		_, err := app.DB().NewQuery("UPDATE armed SET n=n").Execute()
		return err
	}

	var released, rolledBack, releasedInRolledBack string
	got := []string{}
	err := env.app.RunInTransaction(func(tx core.App) error {
		env.nested(tx, true, func(sp core.App) error {
			err := update(sp)
			rolledBack = writer(sp)
			return err
		})
		env.nested(tx, true, func(mid core.App) error {
			env.nested(mid, false, func(sp core.App) error {
				err := update(sp)
				releasedInRolledBack = writer(sp)
				return err
			})
			return nil
		})
		env.nested(tx, false, func(sp core.App) error {
			err := update(sp)
			released = writer(sp)
			return err
		})
		for _, id := range []string{released, rolledBack, releasedInRolledBack} {
			got = append(got, status(tx, id), status(env.app, id))
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{released, rolledBack, releasedInRolledBack} {
		got = append(got, status(env.app, id))
	}

	want := []string{
		"in progress", "in progress", "aborted", "aborted", "aborted", "aborted", // open
		"committed", "aborted", "aborted", // after the commit
	}
	if !slices.Equal(got, want) {
		t.Errorf("statuses = %q, want %q", got, want)
	}
}
