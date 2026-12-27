package apis_test

import (
	"errors"
	"fmt"
	"slices"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/AbdullahZaher/ruxbase/core"
)

var errRolledBack = errors.New("rolled back")

func (env *armEnv) exec(query string) {
	env.t.Helper()
	if _, err := env.app.NonconcurrentDB().NewQuery(query).Execute(); err != nil {
		env.t.Fatal(err)
	}
}

// A hook saves the record in a scoped transaction and the request saves it
// again: the modifiers are applied once.
func TestRecordScopedSaveThenSave(t *testing.T) {
	for _, foreign := range []bool{false, true} {
		env := newArmEnv(t)
		env.exec("GRANT ALL ON armed TO " + core.RLSAnonRole)
		env.exec("DROP POLICY IF EXISTS scoped ON armed; CREATE POLICY scoped ON armed USING (true) WITH CHECK (true)")
		tenant, err := env.app.CreateTenant("Scoped", "scoped")
		if err != nil {
			t.Fatal(err)
		}
		env.onUpdate(func(e *core.RecordRequestEvent) error {
			err := core.RunInScopedTransaction(env.app, core.TransactionScope{Role: core.RLSAnonRole, TenantID: tenant.Id}, func(tx core.App) error { return tx.Save(e.Record) })
			if err != nil {
				t.Log("scoped save", err)
				return err
			}
			o, _ := env.app.FindRecordById("armed", env.id)
			t.Log("after the scoped save n =", o.GetInt("n"))
			if foreign {
				e.Record.Set("title", "again")
			}
			return e.Next()
		})
		if n := env.patch("armed", env.id, `{"n+":1,"tags+":"b"}`, "").GetInt("n"); n != 6 {
			t.Errorf("stored n=%d, want 6", n)
		}
	}
}

// The names of files of a rolled back transaction are not stored.
func TestRecordRolledBackFiles(t *testing.T) {
	for _, noValidate := range []bool{false, true} {
		for _, clone := range []bool{false, true} {
			for _, add := range []bool{false, true} {
				t.Run(fmt.Sprintf("noValidate=%v clone=%v add=%v", noValidate, clone, add), func(t *testing.T) {
					env := newArmEnv(t)
					env.col.Fields.Add(&core.FileField{Name: "files", MaxSelect: 9, MaxSize: 1000})
					if err := env.app.Save(env.col); err != nil {
						t.Fatal(err)
					}
					r, _ := env.app.FindRecordById("armed", env.id)
					r.Set("files", []any{armFile("a.txt"), armFile("b.txt")})
					if err := env.app.Save(r); err != nil {
						t.Fatal(err)
					}
					names := r.GetStringSlice("files")
					env.onUpdate(func(e *core.RecordRequestEvent) error {
						err := env.app.RunInTransaction(func(tx core.App) error {
							o, _ := tx.FindRecordById("armed", env.id)
							o.Set("files+", armFile("foreign.txt"))
							if err := tx.Save(o); err != nil {
								return err
							}
							if err := tx.Save(e.Record); err != nil {
								return err
							}
							if add {
								e.Record.Set("files+", armFile("hook.txt"))
							}
							if clone {
								e.Record = e.Record.Clone()
							}
							return errRolledBack
						})
						if !errors.Is(err, errRolledBack) {
							return err
						}
						if noValidate {
							if err := env.app.SaveNoValidate(e.Record); err != nil {
								return err
							}
							return nil
						}
						return e.Next()
					})
					s := env.patch("armed", env.id, `{"files-":"`+names[0]+`"}`, "")
					for _, f := range s.GetStringSlice("files") {
						if !env.fileExists(f) {
							t.Errorf("clone=%v add=%v MISSING FILE %s", clone, add, f)
						}
					}
					t.Logf("clone=%v add=%v files=%v", clone, add, s.GetStringSlice("files"))
				})
			}
		}
	}
}

// After a rollback a hook reads the value that the transaction started with
// and derives another field from it.
func TestRecordRolledBackValueRead(t *testing.T) {
	for _, clone := range []bool{false, true} {
		env := newArmEnv(t)
		env.onUpdate(func(e *core.RecordRequestEvent) error {
			err := env.app.RunInTransaction(func(tx core.App) error {
				o, _ := tx.FindRecordById("armed", env.id)
				o.Set("n", 100)
				if err := tx.Save(o); err != nil {
					return err
				}
				if err := tx.Save(e.Record); err != nil {
					return err
				}
				if clone {
					e.Record = e.Record.Clone()
				} else {
					e.Record.Set("n+", 1)
				}
				return errRolledBack
			})
			if !errors.Is(err, errRolledBack) {
				return err
			}
			e.Record.Set("title", fmt.Sprint(e.Record.GetInt("n")))
			return e.Next()
		})
		s := env.patch("armed", env.id, `{"n+":1}`, "")
		if s.GetString("title") != fmt.Sprint(s.GetInt("n")) {
			t.Errorf("clone=%v n=%d but the hook read %s", clone, s.GetInt("n"), s.GetString("title"))
		}
	}
}

// A modifier that a hook applies in a rolled back transaction is kept, also when
// it doesn't change the value that the transaction derived.
func TestRecordRolledBackUnchangingModifier(t *testing.T) {
	env := newArmEnv(t)
	env.onUpdate(func(e *core.RecordRequestEvent) error {
		err := env.app.RunInTransaction(func(tx core.App) error {
			other, err := tx.FindRecordById("armed", env.id)
			if err != nil {
				return err
			}
			other.Set("tags", []string{"c"})
			if err := tx.Save(other); err != nil {
				return err
			}
			if err := tx.Save(e.Record); err != nil {
				return err
			}
			e.Record.Set("+tags", "c")
			return errRolledBack
		})
		if !errors.Is(err, errRolledBack) {
			return err
		}
		return e.Next()
	})
	got := env.patch("armed", env.id, `{"tags+":"b"}`, "").GetStringSlice("tags")
	if !slices.Equal(got, []string{"c", "a", "b"}) {
		t.Fatalf("stored tags %v", got)
	}
}

// filesEnv is an armEnv with the files a, b and c in a multiple file field.
func filesEnv(t *testing.T) (*armEnv, []string) {
	t.Helper()
	env := newArmEnv(t)
	env.col.Fields.Add(&core.FileField{Name: "files", MaxSelect: 9, MaxSize: 1000})
	if err := env.app.Save(env.col); err != nil {
		t.Fatal(err)
	}
	record, err := env.app.FindRecordById("armed", env.id)
	if err != nil {
		t.Fatal(err)
	}
	record.Set("files", []any{armFile("a.txt"), armFile("b.txt"), armFile("c.txt")})
	if err := env.app.Save(record); err != nil {
		t.Fatal(err)
	}

	return env, record.GetStringSlice("files")
}

// A file that a hook removes and adds again in a rolled back transaction is kept.
func TestRecordRolledBackRemovedAndAddedFile(t *testing.T) {
	env, names := filesEnv(t)
	env.onUpdate(func(e *core.RecordRequestEvent) error {
		err := env.app.RunInTransaction(func(tx core.App) error {
			other, err := tx.FindRecordById("armed", env.id)
			if err != nil {
				return err
			}
			other.Set("files-", names[1])
			if err := tx.Save(other); err != nil {
				return err
			}
			if err := tx.Save(e.Record); err != nil {
				return err
			}
			e.Record.Set("files-", names[0])
			e.Record.Set("files+", names[0])
			return errRolledBack
		})
		if !errors.Is(err, errRolledBack) {
			return err
		}
		return e.Next()
	})
	got := env.patch("armed", env.id, `{"files-":"`+names[2]+`"}`, "").GetStringSlice("files")
	slices.Sort(got)
	want := []string{names[0], names[1]}
	slices.Sort(want)
	if !slices.Equal(got, want) {
		t.Fatalf("stored files %v, want %v", got, want)
	}
}

// A plain write in a scoped transaction fails and the record is saved again in
// that transaction, which is then rolled back: the modifiers are applied once.
func TestRecordScopedFailedSaveThenSave(t *testing.T) {
	env := newArmEnv(t)
	tenant, err := env.app.CreateTenant("Failed", "failed")
	if err != nil {
		t.Fatal(err)
	}
	env.onUpdate(func(e *core.RecordRequestEvent) error {
		scope := core.TransactionScope{Role: core.RLSAnonRole, TenantID: tenant.Id}
		var failed error
		err := core.RunInScopedTransaction(env.app, scope, func(tx core.App) error {
			if failed = tx.Save(e.Record); failed == nil {
				return errors.New("expected the role to have no access")
			}
			if err := env.app.Save(e.Record); err != nil {
				return err
			}
			return failed
		})
		if failed == nil || !errors.Is(err, failed) {
			return err
		}
		return e.Next()
	})
	if n := env.patch("armed", env.id, `{"n+":1,"tags+":"b"}`, "").GetInt("n"); n != 6 {
		t.Fatalf("stored n=%d, want 6", n)
	}
}

// inRolledBack writes n as another instance, saves the record of the request in
// the same transaction, runs fn and rolls everything back.
func (env *armEnv) inRolledBack(e *core.RecordRequestEvent, fn func()) error {
	err := env.app.RunInTransaction(func(tx core.App) error {
		other, err := tx.FindRecordById("armed", env.id)
		if err != nil {
			return err
		}
		other.Set("n", 1000000)
		if err := tx.Save(other); err != nil {
			return err
		}
		if err := tx.Save(e.Record); err != nil {
			return err
		}
		fn()
		return errRolledBack
	})
	if !errors.Is(err, errRolledBack) {
		return err
	}
	return nil
}

// A goroutine modifies its clone while the transaction is rolled back and the
// clone is saved afterwards: no value of the rolled back transaction is stored.
func TestRecordCloneChangedDuringRollback(t *testing.T) {
	const rounds = 20
	bad := 0
	for range rounds {
		env := newArmEnv(t)
		env.onUpdate(func(e *core.RecordRequestEvent) error {
			var wg sync.WaitGroup
			var ended atomic.Bool
			var clone *core.Record
			n := 0
			err := env.inRolledBack(e, func() {
				clone = e.Record.Clone()
				wg.Go(func() {
					for ; !ended.Load() && n < 5000; n++ {
						clone.Set("n+", 1)
					}
				})
			})
			ended.Store(true)
			wg.Wait()
			if err != nil {
				return err
			}
			if got := clone.GetInt("n"); got != 6+n {
				t.Errorf("the clone has n=%d instead of %d", got, 6+n)
			}
			if err := env.app.Save(clone); err != nil {
				return err
			}
			stored, err := env.app.FindRecordById("armed", env.id)
			if err == nil && stored.GetInt("n") != 6+n {
				bad++
			}
			return err
		})
		env.patch("armed", env.id, `{"n+":1}`, "")
	}
	if bad > 0 {
		t.Errorf("a value of the rolled back transaction was stored in %d of %d rounds", bad, rounds)
	}
}

// Run with -race: clones of a transaction are changed while it is rolled back.
func TestRecordClonesChangedWhileRollingBack(t *testing.T) {
	for range 3 {
		env := newArmEnv(t)
		var wg sync.WaitGroup
		env.onUpdate(func(e *core.RecordRequestEvent) error {
			err := env.inRolledBack(e, func() {
				for range 4 {
					clone := e.Record.Clone()
					wg.Go(func() {
						for i := range 2000 {
							clone.Set("n+", 1)
							_ = clone.GetInt("n")
							if i%100 == 0 {
								_ = clone.Clone().Fresh()
							}
						}
					})
				}
			})
			if err != nil {
				return err
			}
			return e.Next()
		})
		if n := env.patch("armed", env.id, `{"n+":1}`, "").GetInt("n"); n != 6 {
			t.Errorf("n=%d", n)
		}
		wg.Wait()
	}
}

// Run with -race: two goroutines read one clone after the rollback.
func TestRecordCloneReadTogetherAfterRollback(t *testing.T) {
	env := newArmEnv(t)
	env.onUpdate(func(e *core.RecordRequestEvent) error {
		var clone *core.Record
		if err := env.inRolledBack(e, func() { clone = e.Record.Clone() }); err != nil {
			return err
		}
		var wg sync.WaitGroup
		for range 2 {
			wg.Go(func() {
				for range 100 {
					if n := clone.GetInt("n"); n != 6 {
						t.Errorf("read n=%d", n)
						return
					}
				}
			})
		}
		wg.Wait()
		return e.Next()
	})
	env.patch("armed", env.id, `{"n+":1}`, "")
}

// gatedOne is the number 1, which is read only after release is closed.
type gatedOne struct {
	once             *sync.Once // the modifier is applied again after the rollback
	reading, release chan struct{}
}

func (g gatedOne) Float64() float64 {
	g.once.Do(func() {
		close(g.reading)
		<-g.release
	})
	return 1
}

// The transaction is rolled back while a setter runs on a clone: after it has
// read the current value and before it has set the new one.
func TestRecordCloneSetDuringRollback(t *testing.T) {
	env := newArmEnv(t)
	env.onUpdate(func(e *core.RecordRequestEvent) error {
		gate := gatedOne{once: &sync.Once{}, reading: make(chan struct{}), release: make(chan struct{})}
		var clone *core.Record
		var wg sync.WaitGroup
		if err := env.inRolledBack(e, func() {
			clone = e.Record.Clone()
			wg.Go(func() { clone.Set("n+", gate) })
			<-gate.reading
		}); err != nil {
			return err
		}
		close(gate.release)
		wg.Wait()
		if n := clone.GetInt("n"); n != 7 {
			t.Errorf("the clone has n=%d", n)
		}
		return e.Next()
	})
	env.patch("armed", env.id, `{"n+":1}`, "")
}

// A copy of the record of the request keeps its modifiers: they are applied again
// after a rolled back transaction.
func TestRecordCopyKeepsModifiers(t *testing.T) {
	copies := map[string]func(*core.Record) *core.Record{
		"clone": (*core.Record).Clone,
		"fresh": (*core.Record).Fresh,
	}
	for name, copyRecord := range copies {
		for _, inTx := range []bool{true, false} {
			env := newArmEnv(t)
			env.onUpdate(func(e *core.RecordRequestEvent) error {
				err := env.inRolledBack(e, func() {
					e.Record = copyRecord(e.Record)
					if inTx {
						e.Record.Set("n+", 1)
					}
				})
				if err != nil {
					return err
				}
				if !inTx {
					e.Record.Set("n+", 1)
				}
				return e.Next()
			})
			if n := env.patch("armed", env.id, `{"n+":1}`, "").GetInt("n"); n != 7 {
				t.Errorf("%s, changed in the transaction %t: n=%d, want 7", name, inTx, n)
			}
		}
	}
}
