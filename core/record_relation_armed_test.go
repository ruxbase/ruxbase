package core_test

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/AbdullahZaher/ruxbase/core"
	"github.com/AbdullahZaher/ruxbase/tools/filesystem"
	"github.com/AbdullahZaher/ruxbase/tools/types"
)

// ruxbase: the relation check of the armed updates (see record_write.go)

// The modifier is applied again on the locked record because the value changed.
func TestRelationArmedModifierReplayDuringDelete(t *testing.T) {
	for _, scenario := range []struct{ inTx, rollback bool }{{false, false}, {true, false}, {false, true}, {true, true}} {
		inTx, rollback := scenario.inTx, scenario.rollback
		f := newOrphanFixture(t)
		parents := f.collection("parents")
		children := f.collection("children", orphanRel{name: "rel", to: parents, multiple: true})
		kept, other, target := f.record(parents), f.record(parents), f.record(parents)
		child := f.record(children, "rel", kept)

		stale := f.find(child)
		changed := f.find(child)
		changed.Set("rel+", other.Id)
		f.must(f.app.Save(changed))

		core.ArmRecordWrite(stale)
		stale.Set("rel+", target.Id)
		core.BindRecordPatch(stale, nil, []core.RecordPatchOp{{Key: "rel+", Value: target.Id}}, nil)

		op := "armed update"
		if inTx {
			op += " in a transaction"
		}
		deleteErr, writeErr := f.during(
			func(txApp core.App) error { return txApp.Delete(f.find(target)) },
			func() error { return f.save(op, stale) },
			f.validated(children), rollback,
		)
		f.checkNoOrphans(children)
		want := []string{kept.Id, other.Id}
		if rollback {
			// the target stays: the same modifier is applied once
			f.must(writeErr)
			want = append(want, target.Id)
		} else {
			f.must(deleteErr)
			if writeErr == nil || !strings.Contains(writeErr.Error(), "rel: ") {
				t.Errorf("tx=%v: expected the rel error, got %v", inTx, writeErr)
			}
		}
		if ids := f.find(child).GetStringSlice("rel"); !slices.Equal(ids, want) {
			t.Errorf("%+v: unexpected stored ids %v", scenario, ids)
		}
	}
}

// An update that doesn't write the relation needs no check.
func TestRelationArmedOtherFieldDuringDelete(t *testing.T) {
	f := newOrphanFixture(t)
	parents := f.collection("parents")
	children := f.collection("children", orphanRel{name: "rel", to: parents})
	parent := f.record(parents)
	child := f.find(f.record(children, "rel", parent))
	core.ArmRecordWrite(child)
	child.Set("title", "updated")

	deleteErr, writeErr := f.during(
		func(txApp core.App) error { return txApp.Delete(f.find(parent)) },
		func() error { return f.app.Save(child) },
		f.validated(children), false,
	)
	f.must(deleteErr)
	f.must(writeErr)
	f.checkNoOrphans(children)
	if stored := f.find(child); stored.GetString("title") != "updated" || stored.GetString("rel") != "" {
		t.Fatalf("unexpected child %v", stored.FieldsData())
	}
}

// The armed update of a tenant scoped record must not block new references to it.
func TestRelationArmedTenantUpdateDoesNotBlockReferences(t *testing.T) {
	f := newLockFixture(t)
	invoice := f.find(f.newInvoice("1").Id)
	core.ArmRecordWrite(invoice)
	invoice.Set("total", 5)

	err := core.RunWithTenantWriteGuard(f.app, f.tenantId, func(txApp core.App) error {
		if err := txApp.Save(invoice); err != nil {
			return err
		}
		line := core.NewRecord(f.lines)
		line.Set("invoice", invoice.Id)
		return f.app.Save(line)
	})
	if err != nil {
		t.Fatal(err)
	}
}

// A rejected armed update removes its uploaded files too.
func TestRelationArmedRejectedCleanup(t *testing.T) {
	for _, op := range []string{"armed update", "armed update in a transaction"} {
		f := newOrphanFixture(t)
		parents := f.collection("parents")
		children := f.collection("children", orphanRel{name: "rel", to: parents})
		children.Fields.Add(&core.FileField{Name: "file", MaxSelect: 1})
		f.must(f.app.Save(children))
		parent := f.record(parents)

		file, err := filesystem.NewFileFromBytes([]byte("test"), "a.txt")
		f.must(err)
		write := f.find(f.record(children))
		core.ArmRecordWrite(write)
		write.Set("rel", parent.Id)
		write.Set("file", file)

		deleteErr, writeErr := f.during(
			func(txApp core.App) error { return txApp.Delete(f.find(parent)) },
			func() error { return f.save(op, write) },
			f.validated(children), false,
		)
		f.must(deleteErr)
		if writeErr == nil {
			t.Fatalf("%s: expected the write to be rejected", op)
		}

		fsys, err := f.app.NewFilesystem()
		f.must(err)
		files, err := fsys.List(children.Id + "/")
		f.must(err)
		f.must(fsys.Close())
		if len(files) != 0 {
			t.Fatalf("%s: expected no files, got %d", op, len(files))
		}
	}
}

// An armed update of a tenant scoped record in a scoped transaction uses the
// plain statement: it fails like the update of a record that isn't armed.
func TestRelationArmedScopedTenantUpdate(t *testing.T) {
	f := newOrphanFixture(t)
	tenant, err := f.app.CreateTenant("T1", "tt1")
	f.must(err)

	parents := f.collection("parents")
	parents.ListRule, parents.ViewRule = types.Pointer(""), types.Pointer("")
	f.must(f.app.Save(parents))
	docs := core.NewBaseCollection("docs")
	docs.TenantScoped = true
	docs.UpdateRule = types.Pointer("title = 'open'")
	docs.Fields.Add(&core.TextField{Name: core.TenantIdField}, &core.TextField{Name: "title"}, &core.NumberField{Name: "n"},
		&core.RelationField{Name: "rel", CollectionId: parents.Id, MaxSelect: 1})
	f.must(f.app.Save(docs))
	parent := f.record(parents)
	scope := core.TransactionScope{Role: core.RLSAnonRole, TenantID: tenant.Id}
	// enough for a statement with only the changed columns, not for the plain one
	_, err = f.app.NonconcurrentDB().NewQuery(fmt.Sprintf("GRANT SELECT, UPDATE (n, rel) ON docs TO %s", core.RLSAnonRole)).Execute()
	f.must(err)

	for _, title := range []string{"open", "closed"} {
		record := core.NewRecord(docs)
		record.Set(core.TenantIdField, tenant.Id)
		record.Set("title", title)
		f.must(f.app.Save(record))
		record = f.find(record)
		core.ArmRecordWrite(record)
		record.Set("n", 5)
		record.Set("rel", parent.Id)

		err := core.RunInScopedTransaction(f.app, scope, func(tx core.App) error { return tx.Save(record) })
		if err == nil || !strings.Contains(err.Error(), "permission denied") {
			t.Errorf("%s: expected permission denied, got %v", title, err)
		}
		if n := f.find(record).GetInt("n"); n != 0 {
			t.Errorf("%s: stored n=%d", title, n)
		}
	}
}
