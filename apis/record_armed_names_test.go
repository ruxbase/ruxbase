package apis_test

import (
	"errors"
	"fmt"
	"testing"

	"github.com/AbdullahZaher/ruxbase/core"
)

// The names of the collections and fields don't collide with the ones of the
// queries that a shared write runs on their table.
func TestRecordCopyWithAnyName(t *testing.T) {
	fields := []string{"top", "sub", "distance", "x", "t", "w"}
	for _, name := range []string{"t", "w", "top"} {
		for _, inTx := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s tx=%v", name, inTx), func(t *testing.T) {
				env := newArmEnv(t)
				col := core.NewBaseCollection(name)
				col.Fields.Add(&core.NumberField{Name: "n"})
				for _, field := range fields {
					col.Fields.Add(&core.NumberField{Name: field})
				}
				mustSave(t, env.app, col)
				record := core.NewRecord(col)
				record.Set("n", 5)
				mustSave(t, env.app, record)

				original, err := env.app.FindRecordById(col, record.Id)
				if err != nil {
					t.Fatal(err)
				}
				original.Set("n+", 1)
				core.BindRecordPatch(original, nil, []core.RecordPatchOp{{Key: "n+", Value: 1}}, nil)
				copied := original.Clone()

				save := func(app core.App) error { return errors.Join(app.Save(original), app.Save(copied)) }
				if inTx {
					err = env.app.RunInTransaction(save)
				} else {
					err = save(env.app)
				}
				if err != nil {
					t.Fatal(err)
				}

				stored, err := env.app.FindRecordById(col, record.Id)
				if err != nil {
					t.Fatal(err)
				}
				if v := stored.GetInt("n"); v != 6 {
					t.Errorf("stored n=%d, want 6", v)
				}
			})
		}
	}
}
