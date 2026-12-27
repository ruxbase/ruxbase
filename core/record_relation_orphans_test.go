package core_test

import (
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/AbdullahZaher/ruxbase/core"
	"github.com/AbdullahZaher/ruxbase/tests"
	"github.com/AbdullahZaher/ruxbase/tools/hook"
	"github.com/AbdullahZaher/ruxbase/tools/types"
)

// ruxbase: no committed relation may point to a deleted record. The operations
// are ordered with hooks and open transactions, not with random load.

const (
	orphanTimeout = 30 * time.Second
	// how long an operation that neither finished nor waits for a lock is given
	// before the other side continues (it doesn't decide the expected result)
	orphanSettle = 300 * time.Millisecond
)

var errOrphanRollback = errors.New("rollback")

type orphanFixture struct {
	t   *testing.T
	app *tests.TestApp
}

func newOrphanFixture(t *testing.T) *orphanFixture {
	t.Helper()
	app, err := tests.NewTestAppWithConfig(core.BaseAppConfig{DataMaxOpenConns: 10, EncryptionEnv: "pb_test_env"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(app.Cleanup)
	return &orphanFixture{t: t, app: app}
}

type orphanRel struct {
	name                        string
	to                          *core.Collection // nil is a self relation
	cascade, required, multiple bool
}

func (f *orphanFixture) collection(name string, rels ...orphanRel) *core.Collection {
	f.t.Helper()
	c := core.NewBaseCollection(name)
	c.Fields.Add(&core.TextField{Name: "title"}, &core.NumberField{Name: "n"})
	f.must(f.app.Save(c))
	for _, r := range rels {
		target, maxSelect := r.to, 1
		if target == nil {
			target = c
		}
		if r.multiple {
			maxSelect = 5
		}
		c.Fields.Add(&core.RelationField{Name: r.name, CollectionId: target.Id, CascadeDelete: r.cascade, Required: r.required, MaxSelect: maxSelect})
	}
	f.must(f.app.Save(c))
	return c
}

func (f *orphanFixture) must(err error) {
	f.t.Helper()
	if err != nil {
		f.t.Fatal(err)
	}
}

// unsaved returns a new record; rel is a list of field name, related record pairs.
func (f *orphanFixture) unsaved(c *core.Collection, rel ...any) *core.Record {
	r := core.NewRecord(c)
	for i := 0; i < len(rel); i += 2 {
		r.Set(rel[i].(string), []string{rel[i+1].(*core.Record).Id})
	}
	return r
}

func (f *orphanFixture) record(c *core.Collection, rel ...any) *core.Record {
	f.t.Helper()
	r := f.unsaved(c, rel...)
	f.must(f.app.Save(r))
	return r
}

func (f *orphanFixture) find(r *core.Record) *core.Record {
	found, err := f.app.FindRecordById(r.Collection().Name, r.Id)
	if err != nil {
		return nil
	}
	return found
}

func (f *orphanFixture) checkNoOrphans(collections ...*core.Collection) {
	f.t.Helper()
	for _, c := range collections {
		records, err := f.app.FindAllRecords(c)
		f.must(err)
		for _, field := range c.Fields {
			rel, ok := field.(*core.RelationField)
			if !ok {
				continue
			}
			for _, r := range records {
				for _, id := range r.GetStringSlice(rel.Name) {
					if _, err := f.app.FindRecordById(rel.CollectionId, id); err != nil {
						f.t.Errorf("ORPHAN: %s.%s of %s references the deleted record %s", c.Name, rel.Name, r.Id, id)
					}
				}
			}
		}
	}
}

func (f *orphanFixture) hasLockWaiter() bool {
	var total int
	f.must(f.app.DB().NewQuery("SELECT count(*) FROM pg_stat_activity WHERE datname = current_database() AND wait_event_type = 'Lock'").Row(&total))
	return total > 0
}

// start runs op and returns once it completed, waits for a lock or had time to
// reach its own waiting. reached (optional) must be closed by op first.
func (f *orphanFixture) start(op func() error, reached <-chan struct{}) <-chan error {
	f.t.Helper()
	result := make(chan error, 1)
	finished := make(chan struct{})
	go func() { result <- op(); close(finished) }()

	for deadline := time.Now().Add(orphanTimeout); reached != nil; time.Sleep(5 * time.Millisecond) {
		select {
		case <-reached:
			reached = nil
		case <-finished:
			return result
		default:
			if f.hasLockWaiter() {
				return result
			}
			if time.Now().After(deadline) {
				f.t.Fatal("the operation didn't reach its write")
			}
		}
	}
	for deadline := time.Now().Add(orphanSettle); time.Now().Before(deadline); time.Sleep(5 * time.Millisecond) {
		select {
		case <-finished:
			return result
		default:
		}
		if f.hasLockWaiter() {
			return result
		}
	}
	return result
}

func (f *orphanFixture) await(result <-chan error) error {
	f.t.Helper()
	select {
	case err := <-result:
		return err
	case <-time.After(orphanTimeout):
		f.t.Fatal("timeout")
		return nil
	}
}

// validated returns a channel that is closed when a write of c passed its validations.
func (f *orphanFixture) validated(c *core.Collection) <-chan struct{} {
	ch := make(chan struct{})
	closed := false
	fn := func(e *core.RecordEvent) error {
		if !closed {
			closed = true
			close(ch)
		}
		return e.Next()
	}
	f.app.OnRecordCreateExecute(c.Name).BindFunc(fn)
	f.app.OnRecordUpdateExecute(c.Name).BindFunc(fn)
	return ch
}

// during runs first in a transaction, starts second while it is open, and commits or rolls back.
func (f *orphanFixture) during(first func(core.App) error, second func() error, reached <-chan struct{}, rollback bool) (error, error) {
	f.t.Helper()
	var result <-chan error
	firstErr := f.app.RunInTransaction(func(txApp core.App) error {
		if err := first(txApp); err != nil {
			return err
		}
		result = f.start(second, reached)
		if rollback {
			return errOrphanRollback
		}
		return nil
	})
	if errors.Is(firstErr, errOrphanRollback) {
		firstErr = nil
	}
	if result == nil {
		return firstErr, nil
	}
	return firstErr, f.await(result)
}

var orphanKinds = []orphanRel{
	{name: "cascade", cascade: true},
	{name: "required+cascade", required: true, cascade: true},
	{name: "required", required: true},
	{name: "optional"},
	{name: "cascade multiple", cascade: true, multiple: true},
	{name: "required multiple", required: true, multiple: true},
	{name: "optional multiple", multiple: true},
}

func (f *orphanFixture) save(op string, write *core.Record) error {
	if !strings.HasSuffix(op, "in a transaction") {
		return f.app.Save(write)
	}
	return f.app.RunInTransaction(func(txApp core.App) error { return txApp.Save(write) })
}

func TestRelationOrphans(t *testing.T) {
	for _, kind := range orphanKinds {
		for _, self := range []bool{false, true} {
			for _, op := range []string{"create", "update"} {
				name := kind.name + "/" + op
				if self {
					name += " self"
				}

				setup := func(t *testing.T) (f *orphanFixture, child *core.Collection, parent, write *core.Record) {
					f = newOrphanFixture(t)
					rel := kind
					rel.name = "rel"
					if self {
						// a root needs a value-less relation, so it is never required here
						rel.required = false
						child = f.collection("nodes", rel)
						parent = f.record(child)
						write = core.NewRecord(child)
						if op == "update" {
							write = f.find(f.record(child))
						}
					} else {
						rel.to = f.collection("parents")
						child = f.collection("children", rel)
						parent = f.record(rel.to)
						write = core.NewRecord(child)
						if op == "update" {
							write = f.find(f.record(child, "rel", f.record(rel.to)))
						}
					}
					write.Set("rel", []string{parent.Id})
					return
				}

				t.Run(name+" during delete", func(t *testing.T) {
					f, child, parent, write := setup(t)
					deleteErr, writeErr := f.during(
						func(txApp core.App) error { return txApp.Delete(f.find(parent)) },
						func() error { return f.app.Save(write) },
						f.validated(child), false,
					)
					f.must(deleteErr)
					f.checkNoOrphans(child)
					if writeErr == nil {
						t.Error("expected the write to be rejected")
					} else if !strings.Contains(writeErr.Error(), "Failed to find all relation records") {
						t.Errorf("expected the missing relation error, got %v", writeErr)
					}
				})

				t.Run(name+" during a delete that is rolled back", func(t *testing.T) {
					f, child, parent, write := setup(t)
					deleteErr, writeErr := f.during(
						func(txApp core.App) error { return txApp.Delete(f.find(parent)) },
						func() error { return f.app.Save(write) },
						f.validated(child), true,
					)
					f.must(deleteErr)
					f.must(writeErr)
					f.checkNoOrphans(child)
				})

				t.Run(name+" before delete", func(t *testing.T) {
					f, child, parent, write := setup(t)
					writeErr, deleteErr := f.during(
						func(txApp core.App) error { return txApp.Save(write) },
						func() error { return f.app.Delete(f.find(parent)) },
						nil, false,
					)
					// either side may win, but not both
					f.checkNoOrphans(child)
					if writeErr != nil && deleteErr != nil {
						t.Errorf("both failed: %v; %v", writeErr, deleteErr)
					}
				})
			}
		}
	}
}

// An update that doesn't touch the relation writes the old value back.
func TestRelationOrphans_UpdateKeepsReference(t *testing.T) {
	for _, multiple := range []bool{false, true} {
		t.Run(fmt.Sprintf("multiple=%v", multiple), func(t *testing.T) {
			f := newOrphanFixture(t)
			parents := f.collection("parents")
			children := f.collection("children", orphanRel{name: "rel", to: parents, multiple: multiple})
			parent := f.record(parents)
			child := f.find(f.record(children, "rel", parent))
			child.Set("title", "updated")

			deleteErr, _ := f.during(
				func(txApp core.App) error { return txApp.Delete(f.find(parent)) },
				func() error { return f.app.Save(child) },
				f.validated(children), false,
			)
			f.must(deleteErr)
			f.checkNoOrphans(children)
		})
	}
}

// The parent of the reference is deleted by the cascade of its own parent.
func TestRelationOrphans_NestedCascade(t *testing.T) {
	f := newOrphanFixture(t)
	orgs := f.collection("orgs")
	projects := f.collection("projects", orphanRel{name: "org", to: orgs, cascade: true})
	tasks := f.collection("tasks", orphanRel{name: "project", to: projects, cascade: true})
	org := f.record(orgs)
	project := f.record(projects, "org", org)

	deleteErr, _ := f.during(
		func(txApp core.App) error { return txApp.Delete(f.find(org)) },
		func() error { return f.app.Save(f.unsaved(tasks, "project", project)) },
		f.validated(tasks), false,
	)
	f.must(deleteErr)
	f.checkNoOrphans(projects, tasks)
}

// Tenant scoped collections, written in the tenant guard transaction of the API.
func TestRelationOrphans_TenantScoped(t *testing.T) {
	f := newOrphanFixture(t)
	tenant, err := f.app.CreateTenant("Orphans", "orphans")
	f.must(err)

	scoped := func(name string, fields ...core.Field) *core.Collection {
		c := core.NewBaseCollection(name)
		c.TenantScoped = true
		c.ListRule = types.Pointer("")
		c.Fields.Add(&core.TextField{Name: core.TenantIdField})
		c.Fields.Add(fields...)
		f.must(f.app.Save(c))
		return c
	}
	parents := scoped("parents")
	children := scoped("children", &core.RelationField{Name: "rel", CollectionId: parents.Id, CascadeDelete: true, Required: true, MaxSelect: 1})
	parent := core.NewRecord(parents)
	parent.Set(core.TenantIdField, tenant.Id)
	f.must(f.app.Save(parent))
	child := f.unsaved(children, "rel", parent)
	child.Set(core.TenantIdField, tenant.Id)

	deleteErr, writeErr := f.during(
		func(txApp core.App) error { return txApp.Delete(f.find(parent)) },
		func() error {
			return core.RunWithTenantWriteGuard(f.app, tenant.Id, func(txApp core.App) error { return txApp.Save(child) })
		},
		f.validated(children), false,
	)
	f.must(deleteErr)
	f.checkNoOrphans(children)
	if writeErr == nil {
		t.Error("expected the write to be rejected")
	}
}

// A transaction that adds a reference and holds a record that the delete needs
// next. The delete must not be the one that fails.
func TestRelationOrphans_DeleteSurvivesTransactions(t *testing.T) {
	for _, referenceFirst := range []bool{true, false} {
		t.Run(fmt.Sprintf("referenceFirst=%v", referenceFirst), func(t *testing.T) {
			testDeleteSurvivesTransaction(t, referenceFirst)
		})
	}
}

func testDeleteSurvivesTransaction(t *testing.T, referenceFirst bool) {
	f := newOrphanFixture(t)
	orgs := f.collection("orgs")
	projects := f.collection("projects", orphanRel{name: "org", to: orgs, cascade: true})
	tasks := f.collection("tasks", orphanRel{name: "project", to: projects, cascade: true})
	comments := f.collection("comments", orphanRel{name: "task", to: tasks, cascade: true})
	org := f.record(orgs)
	list := []*core.Record{f.record(projects, "org", org), f.record(projects, "org", org)}
	taskOf := map[string]*core.Record{}
	for _, p := range list {
		taskOf[p.Id] = f.record(tasks, "project", p)
	}

	var first string // the project that the cascade deletes first
	var writeResult <-chan error
	locked, taskDeleted := make(chan struct{}), make(chan struct{})

	write := func(other *core.Record) error {
		return f.app.RunInTransaction(func(txApp core.App) error {
			steps := []func() error{
				func() error { return txApp.Save(f.unsaved(comments, "task", taskOf[first])) },
				func() error {
					p, err := txApp.FindRecordById(projects, other.Id)
					if err != nil {
						return err
					}
					p.Set("title", "updated")
					return txApp.Save(p)
				},
			}
			waitForDelete := func() {
				close(locked)
				select {
				case <-taskDeleted:
				case <-time.After(2 * time.Second): // the delete already waits for this transaction
				}
			}
			if !referenceFirst {
				steps[0], steps[1] = steps[1], steps[0]
			}
			if err := steps[0](); err != nil {
				return err
			}
			if !referenceFirst {
				waitForDelete()
			}
			if err := steps[1](); err != nil {
				return err
			}
			if referenceFirst {
				waitForDelete()
			}
			return nil
		})
	}

	// the write starts right before the first project is deleted
	f.app.OnRecordDeleteExecute(projects.Name).Bind(&hook.Handler[*core.RecordEvent]{Priority: -1000, Func: func(e *core.RecordEvent) error {
		if first == "" {
			first = e.Record.Id
			other := list[0]
			if other.Id == first {
				other = list[1]
			}
			writeResult = f.start(func() error { return write(other) }, locked)
		}
		return e.Next()
	}})
	// ... and continues once its task is deleted
	f.app.OnRecordDeleteExecute(tasks.Name).Bind(&hook.Handler[*core.RecordEvent]{Priority: -1000, Func: func(e *core.RecordEvent) error {
		err := e.Next()
		if e.Record.Id == taskOf[first].Id {
			close(taskDeleted)
		}
		return err
	}})

	if err := f.await(f.start(func() error { return f.app.Delete(org) }, nil)); err != nil {
		t.Errorf("the delete failed: %v", err)
	}
	_ = f.await(writeResult)
	f.checkNoOrphans(projects, tasks, comments)
}

// Transactions whose references are gone or satisfied at the end must commit.
func TestRelationOrphans_ValidTransactions(t *testing.T) {
	f := newOrphanFixture(t)
	parents := f.collection("parents")
	children := f.collection("children", orphanRel{name: "rel", to: parents, cascade: true})
	optional := f.collection("optional", orphanRel{name: "rel", to: parents})

	f.must(f.app.RunInTransaction(func(txApp core.App) error {
		parent := f.unsaved(parents)
		if err := txApp.Save(parent); err != nil {
			return err
		}
		if err := txApp.Save(f.unsaved(children, "rel", parent)); err != nil {
			return err
		}
		if err := txApp.Save(f.unsaved(optional, "rel", parent)); err != nil {
			return err
		}
		return txApp.Delete(parent)
	}))
	f.checkNoOrphans(children, optional)

	kept := f.record(parents)
	f.must(f.app.RunInTransaction(func(txApp core.App) error {
		err := txApp.RunInTransaction(func(nested core.App) error {
			parent := f.unsaved(parents)
			if err := nested.Save(parent); err != nil {
				return err
			}
			if err := nested.Save(f.unsaved(children, "rel", parent)); err != nil {
				return err
			}
			return errOrphanRollback
		})
		if !errors.Is(err, errOrphanRollback) {
			return err
		}
		return txApp.Save(f.unsaved(children, "rel", kept))
	}))
	f.checkNoOrphans(children, optional)
}

// The write of a reference from inside the delete with the global app must end.
func TestRelationOrphans_GlobalAppInDeleteHook(t *testing.T) {
	f := newOrphanFixture(t)
	parents := f.collection("parents")
	logs := f.collection("logs", orphanRel{name: "rel", to: parents})
	parent := f.record(parents)
	f.app.OnRecordDeleteExecute(parents.Name).Bind(&hook.Handler[*core.RecordEvent]{Priority: 1000, Func: func(e *core.RecordEvent) error {
		if err := e.Next(); err != nil {
			return err
		}
		_ = f.app.Save(f.unsaved(logs, "rel", e.Record))
		return nil
	}})
	done := make(chan error, 1)
	go func() { done <- f.app.Delete(parent) }()
	f.must(f.await(done))
	f.checkNoOrphans(logs)
}

// The cascade must not work with a copy of the child that was read before a concurrent change.
func TestRelationCascadeSeesConcurrentChildUpdate(t *testing.T) {
	for _, cascade := range []bool{false, true} {
		t.Run(fmt.Sprintf("cascade=%v", cascade), func(t *testing.T) {
			f := newOrphanFixture(t)
			parents := f.collection("parents")
			children := f.collection("children", orphanRel{name: "rel", to: parents, cascade: cascade})
			parent := f.record(parents)
			child := f.find(f.record(children, "rel", parent))
			child.Set("title", "updated")
			if cascade {
				child.Set("rel", "") // detached before the cascade reached it
			}
			writeErr, deleteErr := f.during(
				func(txApp core.App) error { return txApp.Save(child) },
				func() error { return f.app.Delete(parent) },
				nil, false,
			)
			f.must(writeErr)
			f.must(deleteErr)
			stored := f.find(child)
			if stored == nil {
				t.Fatal("the detached child was deleted")
			}
			if stored.GetString("title") != "updated" || stored.GetString("rel") != "" {
				t.Fatalf("unexpected child %v", stored.FieldsData())
			}
		})
	}
}
