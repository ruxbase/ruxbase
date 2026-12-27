package core_test

import (
	"slices"
	"testing"

	"github.com/AbdullahZaher/ruxbase/core"
	"github.com/AbdullahZaher/ruxbase/tools/types"
)

// ruxbase: the delete of records that change while the cascade runs

// Delete and update hooks may save the referencing record with the global app.
func TestRelationCascadeGlobalAppInChildHook(t *testing.T) {
	for _, cascade := range []bool{true, false} {
		f := newOrphanFixture(t)
		parents := f.collection("parents")
		children := f.collection("children", orphanRel{name: "rel", to: parents, cascade: cascade})
		parent := f.record(parents)
		child := f.record(children, "rel", parent)

		called := 0
		hook := func(e *core.RecordEvent) error {
			if called++; called == 1 {
				other := f.find(e.Record)
				other.Set("title", "from the hook")
				if err := f.app.Save(other); err != nil {
					return err
				}
			}
			return e.Next()
		}
		if cascade {
			f.app.OnRecordDelete(children.Name).BindFunc(hook)
		} else {
			f.app.OnRecordUpdate(children.Name).BindFunc(hook)
		}

		done := make(chan error, 1)
		go func() { done <- f.app.Delete(f.find(parent)) }()
		f.must(f.await(done))
		f.checkNoOrphans(children)
		if stored := f.find(child); cascade != (stored == nil) || (!cascade && stored.GetString("title") != "from the hook") {
			t.Errorf("cascade=%v: unexpected child %v", cascade, stored)
		}
	}
}

// The cascade follows the value that the child has at its delete.
func TestRelationCascadeChildChangedBeforeDelete(t *testing.T) {
	f := newOrphanFixture(t)
	parents := f.collection("parents")
	children := f.collection("children", orphanRel{name: "rel", to: parents, cascade: true, multiple: true})
	children.ListRule = types.Pointer("")
	f.must(f.app.Save(children))
	grand := f.collection("grandchildren", orphanRel{name: "child", to: children, cascade: true})

	for _, keep := range []bool{true, false} {
		parent, other := f.record(parents), f.record(parents)
		child := f.record(children, "rel", parent)
		grandchild := f.record(grand, "child", child)

		changed := false
		id := f.app.OnRecordDelete(children.Name).BindFunc(func(e *core.RecordEvent) error {
			if !changed && e.Record.Id == child.Id {
				changed = true
				c := f.find(child)
				if keep {
					c.Set("rel+", other.Id) // another reference
				} else {
					c.Set("rel", []string{other.Id}) // moved
				}
				// without validation, a save that keeps the reference to the
				// record being deleted would be rejected
				if err := f.app.SaveNoValidate(c); err != nil {
					return err
				}
			}
			return e.Next()
		})

		success := 0
		sid := f.app.OnRecordAfterDeleteSuccess(children.Name).BindFunc(func(e *core.RecordEvent) error {
			success++
			return e.Next()
		})

		f.must(f.app.Delete(f.find(parent)))
		f.app.OnRecordDelete(children.Name).Unbind(id)
		f.app.OnRecordAfterDeleteSuccess(children.Name).Unbind(sid)

		stored := f.find(child)
		if stored == nil || !slices.Equal(stored.GetStringSlice("rel"), []string{other.Id}) {
			t.Fatalf("keep=%v: unexpected child %v", keep, stored)
		}
		if f.find(grandchild) == nil || success != 0 {
			t.Fatalf("keep=%v: the child was partly deleted (success hooks %d)", keep, success)
		}
		f.checkNoOrphans(children, grand)
	}
}

// An unset keeps the changes that were made while its hooks ran.
func TestRelationCascadeUnsetKeepsHookChanges(t *testing.T) {
	for _, required := range []bool{false, true} {
		f := newOrphanFixture(t)
		parents := f.collection("parents")
		children := f.collection("children", orphanRel{name: "rel", to: parents, multiple: true, required: required})
		parent, kept, added := f.record(parents), f.record(parents), f.record(parents)
		child := f.unsaved(children)
		child.Set("rel", []string{parent.Id, kept.Id})
		f.must(f.app.Save(child))

		changed := false
		f.app.OnRecordUpdate(children.Name).BindFunc(func(e *core.RecordEvent) error {
			if !changed {
				changed = true
				c := f.find(child)
				c.Set("title", "from the hook")
				c.Set("rel", []string{parent.Id, added.Id})
				if err := f.app.SaveNoValidate(c); err != nil {
					return err
				}
			}
			return e.Next()
		})

		f.must(f.app.Delete(f.find(parent)))

		stored := f.find(child)
		if stored.GetString("title") != "from the hook" || !slices.Equal(stored.GetStringSlice("rel"), []string{added.Id}) {
			t.Fatalf("required=%v: unexpected child %v", required, stored.FieldsData())
		}
		f.checkNoOrphans(children)
	}
}
