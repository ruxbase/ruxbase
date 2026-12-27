package core_test

import (
	"strings"
	"testing"
	"time"

	"github.com/AbdullahZaher/ruxbase/core"
)

// ruxbase: the deleting transaction updated the record before it deletes it, so
// a locking read with SKIP LOCKED follows the newer version and would wait

// waitFixture has a user, a project that the user both leads and owns and a task
// of the project. Deleting the user first unsets the lead of the project (an
// update) and then deletes it.
type waitFixture struct {
	*orphanFixture
	users, projects, tasks *core.Collection
	user, project, task    *core.Record
}

func newWaitFixture(t *testing.T) *waitFixture {
	f := &waitFixture{orphanFixture: newOrphanFixture(t)}
	f.users = f.collection("members")
	f.projects = f.collection("projects",
		orphanRel{name: "a_lead", to: f.users},
		orphanRel{name: "owner", to: f.users, cascade: true})
	f.tasks = f.collection("tasks", orphanRel{name: "project", to: f.projects, cascade: true})
	f.user = f.record(f.users)
	f.project = f.record(f.projects, "a_lead", f.user, "owner", f.user)
	f.task = f.record(f.tasks, "project", f.project)
	return f
}

// A transaction that holds a record of the cascade and adds a new relation must
// not make the delete fail.
func TestRelationWaitUpdatedThenDeleted(t *testing.T) {
	for _, explicit := range []bool{true, false} {
		for range 3 {
			f := newWaitFixture(t)

			held, goOn := make(chan struct{}), make(chan struct{})
			writer := f.start(func() error {
				return f.app.RunInTransaction(func(tx core.App) error {
					task, err := tx.FindRecordById(f.tasks, f.task.Id)
					if err != nil {
						return err
					}
					task.Set("title", "x")
					if err := tx.Save(task); err != nil {
						return err
					}
					if err := tx.Save(f.unsaved(f.tasks, "project", f.project)); err != nil {
						return err
					}
					close(held)
					<-goOn
					return nil
				})
			}, nil)
			<-held

			deleted := f.start(func() error {
				if !explicit {
					return f.app.Delete(f.find(f.user))
				}
				return f.app.RunInTransaction(func(tx core.App) error {
					project, err := tx.FindRecordById(f.projects, f.project.Id)
					if err != nil {
						return err
					}
					project.Set("title", "closing")
					if err := tx.Save(project); err != nil {
						return err
					}
					return tx.Delete(project)
				})
			}, nil)
			close(goOn)

			f.must(f.await(deleted))
			f.await(writer) // rejected, or committed before the delete
			f.checkNoOrphans(f.tasks, f.projects)
		}
	}
}

// A delete hook writes a new relation with the global app: the delete waits for
// the hook, so the write must give up.
func TestRelationWaitGlobalAppDuringDelete(t *testing.T) {
	f := newWaitFixture(t)
	logs := f.collection("logs", orphanRel{name: "project", to: f.projects})

	var writeErr error
	var took time.Duration
	f.app.OnRecordDelete(f.projects.Name).BindFunc(func(e *core.RecordEvent) error {
		if err := e.Next(); err != nil {
			return err
		}
		start := time.Now()
		writeErr = f.app.Save(f.unsaved(logs, "project", e.Record))
		took = time.Since(start)
		return nil
	})

	f.must(f.await(f.start(func() error { return f.app.Delete(f.find(f.user)) }, nil)))
	f.checkRejected(writeErr, took)
	f.checkNoOrphans(logs, f.projects)
}

// The limit holds for a write whose related record stays locked, outside and
// inside of a transaction.
func TestRelationWaitLimit(t *testing.T) {
	for _, inTx := range []bool{false, true} {
		f := newOrphanFixture(t)
		parents := f.collection("parents")
		children := f.collection("children", orphanRel{name: "rel", to: parents})
		parent := f.record(parents)

		var writeErr error
		var took time.Duration
		f.must(f.app.RunInTransaction(func(tx core.App) error {
			p, err := tx.FindRecordById(parents, parent.Id)
			if err != nil {
				return err
			}
			p.Set("title", "x")
			if err := tx.Save(p); err != nil {
				return err
			}
			if err := tx.Delete(p); err != nil {
				return err
			}

			op := "create"
			if inTx {
				op += " in a transaction"
			}
			start := time.Now()
			// the delete stays open until the write ends
			writeErr = f.await(f.start(func() error { return f.save(op, f.unsaved(children, "rel", parent)) }, nil))
			took = time.Since(start)
			return nil
		}))

		f.checkRejected(writeErr, took)
		f.checkNoOrphans(children)
	}
}

func (f *orphanFixture) checkRejected(writeErr error, took time.Duration) {
	f.t.Helper()
	if writeErr == nil || !strings.Contains(writeErr.Error(), "Failed to find all relation records") {
		f.t.Errorf("expected the relation error, got %v", writeErr)
	}
	if took > 6*time.Second {
		f.t.Errorf("the write took %v", took)
	}
}
