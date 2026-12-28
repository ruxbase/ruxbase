package apis_test

import (
	"errors"
	"fmt"
	"testing"

	"github.com/AbdullahZaher/ruxbase/core"
	"github.com/AbdullahZaher/ruxbase/forms"
	"github.com/AbdullahZaher/ruxbase/tools/types"
)

const newCopyID = "copyofarmed0001"

// runCopyRequest runs fn in the update request hook of an n+1 request, in the
// given mode, before the request saves its record.
func runCopyRequest(t *testing.T, mode string, fn func(env *armEnv, app core.App, record *core.Record)) *armEnv {
	t.Helper()
	env := newArmEnv(t)
	env.batch = mode == "batch"
	env.onUpdate(func(e *core.RecordRequestEvent) error {
		if mode != "tx" {
			fn(env, e.App, e.Record)
			return e.Next()
		}
		outer := e.App
		defer func() { e.App = outer }()
		return outer.RunInTransaction(func(tx core.App) error {
			e.App = tx
			fn(env, tx, e.Record)
			return e.Next()
		})
	})
	env.patch("armed", env.id, `{"n+":1}`, "")
	return env
}

func copyModes(t *testing.T, fn func(t *testing.T, mode string, copyOf func(*core.Record) *core.Record)) {
	copies := map[string]func(*core.Record) *core.Record{
		"Clone": (*core.Record).Clone,
		"Fresh": (*core.Record).Fresh,
	}
	for name, copyOf := range copies {
		for _, mode := range []string{"plain", "tx", "batch"} {
			t.Run(fmt.Sprintf("%s %s", name, mode), func(t *testing.T) { fn(t, mode, copyOf) })
		}
	}
}

// asNew turns a copy into a new record with its own id.
func asNew(record *core.Record) {
	record.MarkAsNew()
	record.Id = newCopyID
	record.Set("doc", "")
}

func (env *armEnv) expectRow(id string, n int) {
	env.t.Helper()
	r, err := env.app.FindRecordById("armed", id)
	if err != nil {
		env.t.Fatal(err)
	}
	if v := r.GetInt("n"); v != n {
		env.t.Errorf("stored n=%d of %s, want %d", v, id, n)
	}
}

func mustSave(t *testing.T, app core.App, record core.Model) {
	t.Helper()
	if err := app.Save(record); err != nil {
		t.Error(err)
	}
}

// A copy saved as a new record is independent: the request keeps its increment
// and the new record gets it once.
func TestRecordCopySavedAsNew(t *testing.T) {
	copyModes(t, func(t *testing.T, mode string, copyOf func(*core.Record) *core.Record) {
		env := runCopyRequest(t, mode, func(env *armEnv, app core.App, record *core.Record) {
			duplicate := copyOf(record)
			asNew(duplicate)
			mustSave(t, app, duplicate)
			duplicate.Set("title", "duplicate")
			mustSave(t, app, duplicate)
		})
		env.expect(6)
		env.expectRow(newCopyID, 6)
	})
}

func TestRecordCopyMovedToAnotherRow(t *testing.T) {
	copyModes(t, func(t *testing.T, mode string, copyOf func(*core.Record) *core.Record) {
		env := runCopyRequest(t, mode, func(env *armEnv, app core.App, record *core.Record) {
			other := core.NewRecord(env.col)
			other.Id = newCopyID
			mustSave(t, app, other)

			duplicate := copyOf(record)
			duplicate.Set("doc", "")
			duplicate.Id = newCopyID
			duplicate.MarkAsNotNew()
			mustSave(t, app, duplicate)
			duplicate.Set("title", "duplicate")
			mustSave(t, app, duplicate)
		})
		env.expect(6)
		env.expectRow(newCopyID, 6)
	})
}

// The copy stays a copy of the row if it isn't saved as another one.
func TestRecordCopyNotSavedElsewhere(t *testing.T) {
	failures := map[string]func(t *testing.T, app core.App, duplicate *core.Record){
		"changed id": func(t *testing.T, app core.App, duplicate *core.Record) {
			id := duplicate.Id
			duplicate.Id = newCopyID
			if err := app.Save(duplicate); err == nil {
				t.Error("expected the primary key change to fail")
			}
			duplicate.Id = id
		},
		"failed insert": func(t *testing.T, app core.App, duplicate *core.Record) {
			id := duplicate.Id
			duplicate.MarkAsNew()
			// a savepoint, so that the failure doesn't abort an open transaction
			err := app.RunInTransaction(func(tx core.App) error { return tx.Save(duplicate) })
			if err == nil {
				t.Error("expected the insert of an existing id to fail")
			}
			duplicate.Id = id
			duplicate.MarkAsNotNew()
		},
		"rolled back insert": func(t *testing.T, app core.App, duplicate *core.Record) {
			id := duplicate.Id
			err := app.RunInTransaction(func(tx core.App) error {
				duplicate.MarkAsNew()
				duplicate.Id = newCopyID
				if err := tx.Save(duplicate); err != nil {
					return err
				}
				return errRollback
			})
			if !errors.Is(err, errRollback) {
				t.Error(err)
			}
			duplicate.Id = id
			duplicate.MarkAsNotNew()
		},
	}
	for name, failure := range failures {
		t.Run(name, func(t *testing.T) {
			copyModes(t, func(t *testing.T, mode string, copyOf func(*core.Record) *core.Record) {
				env := runCopyRequest(t, mode, func(env *armEnv, app core.App, record *core.Record) {
					duplicate := copyOf(record)
					duplicate.Set("doc", record.GetString("doc"))
					failure(t, app, duplicate)
					mustSave(t, app, duplicate)
					env.sql("SELECT 1")
				})
				env.expect(6)
			})
		})
	}
}

// A dry submit of the request record, or of a copy, leaves nothing behind.
func TestRecordDrySubmitKeepsIncrement(t *testing.T) {
	copyModes(t, func(t *testing.T, mode string, copyOf func(*core.Record) *core.Record) {
		for name, submitted := range map[string]func(*core.Record) *core.Record{
			"record": func(r *core.Record) *core.Record { return r },
			"copy":   copyOf,
		} {
			t.Run(name, func(t *testing.T) {
				env := runCopyRequest(t, mode, func(env *armEnv, app core.App, record *core.Record) {
					form := forms.NewRecordUpsert(app, submitted(record))
					err := form.DrySubmit(func(tx core.App, saved *core.Record) error { //nolint:staticcheck // still public
						r, err := tx.FindRecordById("armed", saved.Id)
						if err == nil && r.GetInt("n") != 6 {
							t.Errorf("dry saved n=%d, want 6", r.GetInt("n"))
						}
						return err
					})
					if err != nil {
						t.Error(err)
					}
					// the armed write of the request is still the first one, which
					// keeps the changes of others
					if mode == "plain" {
						env.sql("UPDATE armed SET n=n+1, title='other'")
					}
				})
				want := 6
				if mode == "plain" {
					want = 7
					r, err := env.app.FindRecordById("armed", env.id)
					if err != nil {
						t.Fatal(err)
					}
					if v := r.GetString("title"); v != "other" {
						t.Errorf("stored title=%q, want the one of the other write", v)
					}
				}
				env.expect(want)
			})
		}
	})
}

// A rule that rejects the stored result of a copy's save refuses it.
func TestRecordCopySaveRejectedByRule(t *testing.T) {
	copyModes(t, func(t *testing.T, mode string, copyOf func(*core.Record) *core.Record) {
		env := newArmEnv(t)
		env.batch = mode == "batch"
		env.col.UpdateRule = types.Pointer("n < 10")
		mustSave(t, env.app, env.col)
		env.onUpdate(func(e *core.RecordRequestEvent) error {
			duplicate := copyOf(e.Record)
			duplicate.Set("title", "copy")
			env.sql("UPDATE armed SET n=4711")
			err := e.App.Save(duplicate)
			if err == nil {
				t.Error("expected the rule to reject the save of the copy")
			}
			r, findErr := env.app.FindRecordById("armed", env.id)
			if findErr != nil {
				return findErr
			}
			if r.GetInt("n") != 4711 || r.GetString("title") != "old" {
				t.Errorf("the rejected save wrote n=%d title=%q", r.GetInt("n"), r.GetString("title"))
			}
			env.sql("UPDATE armed SET n=5")
			return e.Next()
		})
		env.patch("armed", env.id, `{"n+":1}`, "")
		env.expect(6)
	})
}

// A copy that is inserted again with the same id is a new record: its later
// saves don't apply the modifier once more.
func TestRecordCopyInsertedAgain(t *testing.T) {
	for _, inTx := range []bool{false, true} {
		t.Run(fmt.Sprintf("tx=%v", inTx), func(t *testing.T) {
			env := newArmEnv(t)
			_, copied := env.pair(false)
			stored, err := env.app.FindRecordById("armed", env.id)
			if err != nil {
				t.Fatal(err)
			}

			save := func(app core.App) error {
				if err := app.Delete(stored); err != nil {
					return err
				}
				copied.MarkAsNew()
				copied.Set("doc", "")
				if err := app.Save(copied); err != nil {
					return err
				}
				copied.Set("title", "again")
				return app.Save(copied)
			}
			if inTx {
				err = env.app.RunInTransaction(save)
			} else {
				err = save(env.app)
			}
			if err != nil {
				t.Fatal(err)
			}
			env.expect(6)
		})
	}
}
