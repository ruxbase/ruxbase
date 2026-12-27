package core

// ruxbase: the cascade delete of a record that can change meanwhile
//
// The referencing records aren't locked while their hooks run, a hook may save
// them with another app. Instead, the delete statement itself requires that the
// record still has no other reference than the deleted one, and an update locks
// and reads the record right before writing it.

import (
	"database/sql"
	"errors"
	"fmt"
	"reflect"
	"slices"

	"ganigeorgiev.com/pocketbase/dbx"
)

// cascadeAttempts is how often a referencing record that keeps changing is read again.
const cascadeAttempts = 5

// errCascadeChanged means that the record changed since the cascade read it.
var errCascadeChanged = errors.New("the referencing record changed during the delete")

// cascadeDeleteRecord deletes record unless it stopped referencing only
// parentId, in which case it returns errCascadeChanged and changes nothing.
func cascadeDeleteRecord(app App, record *Record, field *RelationField, parentId string) error {
	column := "[[" + field.Name + "]]"
	condition := column + "={:ruxbase_parent}"
	if field.IsMultiple() {
		condition = "jsonb_exists(" + column + ", {:ruxbase_parent}) AND NOT EXISTS (SELECT 1 FROM jsonb_array_elements_text(" +
			column + ") AS ruxbase_v(v) WHERE ruxbase_v.v NOT IN ('', {:ruxbase_parent}))"
	}

	record.onlyIfMatching = dbx.NewExp(condition, dbx.Params{"ruxbase_parent": parentId})
	defer func() { record.onlyIfMatching = nil }()

	// a savepoint, so that the writes of the delete hooks are undone too
	return app.RunInTransaction(func(txApp App) error {
		return txApp.Delete(record)
	})
}

// deleteModelRow runs the delete statement of model.
func deleteModelRow(db dbx.Builder, model Model, pk string) error {
	where := dbx.Expression(dbx.HashExp{idColumn: pk})

	var condition dbx.Expression
	if record := recordOfModel(model); record != nil {
		condition = record.onlyIfMatching
	}
	if condition != nil {
		where = dbx.And(where, condition)
	}

	affected, err := executeAffected(db.Delete(model.TableName(), where))
	if err != nil || affected > 0 || condition == nil {
		return err
	}

	// eg. suppressed by a trigger: the record still matches
	var found string
	err = db.Select(idColumn).From(model.TableName()).Where(where).Row(&found)
	if errors.Is(err, sql.ErrNoRows) {
		return errCascadeChanged
	}

	return err
}

// cascadeUnset marks the save that removes a deleted record from a relation.
type cascadeUnset struct {
	field    *RelationField
	parentId string
}

// cascadeUnsetRecord saves record without the reference to parentId, or
// returns errCascadeChanged and changes nothing if the stored record now needs
// another action.
func cascadeUnsetRecord(app App, record *Record, field *RelationField, parentId string) error {
	record.cascadeUnset = &cascadeUnset{field, parentId}
	defer func() { record.cascadeUnset = nil }()

	// without validation because it is possible that another relation field to
	// have a reference to a previous deleted record
	return app.RunInTransaction(func(txApp App) error {
		return txApp.SaveNoValidate(record)
	})
}

// mergeStoredRecord runs right before the update of a cascade unset. It locks
// the record and keeps the stored value of every column that the save doesn't
// change, so that changes made since the record was read aren't overwritten.
func mergeStoredRecord(app App, model Model, data map[string]any) error {
	record := recordOfModel(model)
	if record == nil || record.cascadeUnset == nil {
		return nil
	}
	field, parentId := record.cascadeUnset.field, record.cascadeUnset.parentId

	var stored *Record
	err := runWithSessionRole(app, func() (err error) {
		stored, err = app.FindRecordById(record.Collection(), record.Id, func(q *dbx.SelectQuery) error {
			q.PostFragment("FOR NO KEY UPDATE")
			return nil
		})
		return err
	})
	if errors.Is(err, sql.ErrNoRows) {
		return errCascadeChanged
	}
	if err != nil {
		return err
	}

	loaded := record.Original()
	for _, r := range []*Record{loaded, stored} {
		ids := r.GetStringSlice(field.Name)
		r.Set(field.Name, slices.DeleteFunc(ids, func(id string) bool { return id == parentId }))
	}
	left := len(stored.GetStringSlice(field.Name))

	before, err := loaded.DBExport(app)
	if err != nil {
		return err
	}
	current, err := stored.DBExport(app)
	if err != nil {
		return err
	}

	for name, value := range data {
		if !reflect.DeepEqual(value, before[name]) {
			continue // changed by this save
		}
		if name == field.Name && left == 0 && (field.Required || field.CascadeDelete) {
			return errCascadeChanged
		}
		data[name] = current[name]
		record.SetRaw(name, stored.GetRaw(name))
	}

	return nil
}

// errCascadeKeepsChanging is the error of a delete that gave up.
func errCascadeKeepsChanging(record *Record) error {
	return fmt.Errorf("%w: record %s (%s collection)", errCascadeChanged, record.Id, record.Collection().Name)
}

// recordOfModel returns the record of a record model, or nil.
func recordOfModel(model Model) *Record {
	if event, ok := newRecordEventFromModelEvent(&ModelEvent{Model: model}); ok {
		return event.Record
	}
	return nil
}
