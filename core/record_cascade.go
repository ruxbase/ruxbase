package core

// ruxbase: the cascade delete of a record that can change meanwhile
//
// The referencing records aren't locked while their hooks run, a hook may save
// them with another app. Instead, a record is locked and checked right before
// its delete or update statement.
//
// Only the changes of other transactions count. A record that the hooks or
// triggers of the delete have written is deleted or saved as it was read.

import (
	"database/sql"
	"errors"
	"fmt"
	"reflect"
	"slices"

	"ganigeorgiev.com/pocketbase/dbx"
)

// writtenByTxSQL reports whether the visible version of the row was written by
// the current transaction or one of its savepoints: no other transaction in
// progress is visible. age() is the distance of xmin from the current
// transaction id, which gives the 64 bit id of xmin.
//
// It must only be used for rows that were changed since they were read, the
// computed id of a very old row could be one of the future.
const writtenByTxSQL = "pg_xact_status(CAST(CAST(CAST(CAST(pg_current_xact_id() AS text) AS bigint) - age(xmin) AS text) AS xid8))" +
	" IS NOT DISTINCT FROM 'in progress'"

// writtenByTx reports whether the current transaction has written the record.
func writtenByTx(app App, record *Record) (bool, error) {
	var id string
	err := runWithSessionRole(app, func() error {
		return app.NonconcurrentDB().Select(idColumn).From(record.TableName()).
			Where(dbx.HashExp{idColumn: record.Id}).
			AndWhere(dbx.NewExp(writtenByTxSQL)).
			Row(&id)
	})
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	return err == nil, err
}

// cascadeAttempts is how often a referencing record that keeps changing is read again.
const cascadeAttempts = 5

// errCascadeChanged means that the record changed since the cascade read it.
var errCascadeChanged = errors.New("the referencing record changed during the delete")

// cascadeDeleteRecord deletes record unless another transaction changed it so
// that it no longer references only parentId, in which case it returns
// errCascadeChanged and changes nothing.
func cascadeDeleteRecord(app App, record *Record, field *RelationField, parentId string) error {
	record.cascadeDelete = &cascadeRef{field, parentId}
	defer func() { record.cascadeDelete = nil }()

	// a savepoint, so that the writes of the delete hooks are undone too
	return app.RunInTransaction(func(txApp App) error {
		return txApp.Delete(record)
	})
}

// changedSQL reports whether the cascade must not delete the row anymore.
func (r *cascadeRef) changedSQL() string {
	column := "[[" + r.field.Name + "]]"
	only := column + "={:ruxbase_parent}"
	if r.field.IsMultiple() {
		only = "jsonb_exists(" + column + ", {:ruxbase_parent}) AND NOT EXISTS (SELECT 1 FROM jsonb_array_elements_text(" +
			column + ") AS ruxbase_v(v) WHERE ruxbase_v.v NOT IN ('', {:ruxbase_parent}))"
	}

	// CASE, so that writtenByTxSQL is evaluated only for changed rows
	return "CASE WHEN " + only + " THEN FALSE ELSE NOT (" + writtenByTxSQL + ") END"
}

// lockCascadedRecord runs right before the delete statement of model. If it is
// a cascade delete, it locks the record and returns errCascadeChanged if the
// record must not be deleted anymore.
func lockCascadedRecord(app App, model Model) error {
	record := recordOfModel(model)
	if record == nil || record.cascadeDelete == nil {
		return nil
	}

	db := app.NonconcurrentDB()
	query := db.NewQuery("SELECT " + record.cascadeDelete.changedSQL() +
		" FROM " + db.QuoteSimpleTableName(record.TableName()) + " WHERE [[id]]={:ruxbase_id} FOR UPDATE").
		Bind(dbx.Params{"ruxbase_parent": record.cascadeDelete.parentId, "ruxbase_id": record.LastSavedPK()})

	var changed bool
	err := runWithSessionRole(app, func() error { return query.Row(&changed) })
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return nil // nothing to delete
	case err != nil:
		return err
	case changed:
		return errCascadeChanged
	}

	return nil
}

// cascadeRef is the reference to the deleted record that a cascade delete or
// update of a referencing record removes.
type cascadeRef struct {
	field    *RelationField
	parentId string
}

// cascadeUnsetRecord saves record without the reference to parentId, or
// returns errCascadeChanged and changes nothing if the stored record now needs
// another action.
func cascadeUnsetRecord(app App, record *Record, field *RelationField, parentId string) error {
	record.cascadeUnset = &cascadeRef{field, parentId}
	defer func() { record.cascadeUnset = nil }()

	// without validation because it is possible that another relation field to
	// have a reference to a previous deleted record
	return app.RunInTransaction(func(txApp App) error {
		return txApp.SaveNoValidate(record)
	})
}

// mergeStoredRecord runs right before the update of a cascade unset. It locks
// the record and, if another transaction changed it, keeps the stored value of
// every column that the save doesn't change.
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
		return nil // nothing to update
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

	if reflect.DeepEqual(before, current) {
		return nil
	}
	if own, err := writtenByTx(app, stored); err != nil || own {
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
		record.setStoredValue(name, stored.GetRaw(name))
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
