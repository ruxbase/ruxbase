package core

// ruxbase: the updates of a request record, which keep the concurrent changes of
// others.
//
// Every save of a request record (see record_base.go) writes only the columns
// that differ from their base. The columns derived from the base (modifiers,
// files and [RequireUnchanged]) are written on condition that the base value is
// still the stored one, otherwise the row is locked and the change is applied to
// the stored value. The row is also locked for a record that shares an unsaved
// change with its copies.

import (
	"errors"

	"ganigeorgiev.com/pocketbase/dbx"
)

// ErrRecordChanged is returned when a column protected with
// [RequireUnchanged] has another stored value.
var ErrRecordChanged = errors.New("the record changed during the request")

// recordWrite is the result of a save of a request record.
type recordWrite struct {
	missing  bool           // the record no longer exists
	columns  map[string]any // the written values
	replaced map[string]any // the stored values that the derived columns replaced
	derived  map[string]any // written values that differ from the instance ones
	row      *Record        // the stored record after the write (nil if unknown)
	ops      []*patchOpID   // the stored modifier operations
	changes  map[string]*patchOpID
	seq      uint64               // see writeSeq
	writer   opWriter             // of the transaction that wrote the row
	known    map[string]baseValue // of the writer, see knownValues
}

type requestSave struct {
	app      *BaseApp
	model    Model
	record   *Record
	validate bool
	writeApp App
	result   *recordWrite
	changes  map[string]*patchOpID // of the exported columns
	claimed  bool                  // the first write of an armed record
	once     bool                  // a credential write in a transaction of the caller
	shared   bool                  // the modifiers are shared with copies, see record_write_shared.go
	writer   opWriter              // of the last statement, see update
	others   *copyStores           // of the locked row
	plain    bool                  // a plain write of a scoped role
}

func (app *BaseApp) saveRequestRecord(writeApp App, model Model, record *Record, validate bool) error {
	w := &requestSave{app: app, model: model, record: record, validate: validate, writeApp: writeApp}
	w.shared = record.sharesModifiers()
	lock := w.shared || record.needsLock(writeApp) || record.awaitsOpenWrite(writeApp)
	w.claimed = record.claimArm()

	if err := w.run(lock); err != nil {
		if w.claimed {
			record.arm.spent.Store(false)
		}
		return err
	}

	record.markSaved()
	record.lastWrite = w.result
	w.finish(writeApp, w.result)
	record.settleIdentity(writeApp, w.result.columns)
	if !w.result.missing {
		record.noteStored(writeApp, w.result)
	}

	return nil
}

func (w *requestSave) run(lock bool) error {
	write := func(int) error {
		w.result = nil
		if lock {
			return w.app.writeChecked(w.writeApp, w.locked)
		}
		return w.fast(w.writeApp)
	}

	if lock && w.writeApp.IsTransactional() {
		return write(1) // a retry in the caller's transaction would keep its locks
	}

	return retryUnlessOnce(&w.once, write, defaultMaxLockRetries)
}

// fast writes with a single statement, on condition that the values from
// which the written ones were derived are still the stored ones.
func (w *requestSave) fast(app App) error {
	data, err := w.export(app, nil)
	if err != nil {
		return err
	}
	if w.record.changesCredentials(data) {
		w.once = app.IsTransactional()
		write := func(txApp App) error { return w.conditional(txApp, data) }
		return writeCredentialsChecked(app, w.record, w.model, data, write, func() *recordWrite {
			return w.result
		})
	}

	if err := w.conditional(app, data); err != nil {
		// a single statement can have been committed
		if appTx(app) == nil && isOutcomeUnknownError(err) {
			// the plain changes under the modifiers, see takenOps
			ops := w.record.takenOps(app, nil, nil)
			unknown := &recordWrite{columns: data, changes: w.changes, seq: writeSeq.Add(1), ops: ops}
			w.record.shareUnknown(unknown, opWriter{}, &writeOutcome{})
		}
		return err
	}
	if (appTx(app) != nil || w.record.sharedSet() != nil) && !w.result.missing {
		return w.record.markSharedWrite(app, w.model.TableName(), w.model.LastSavedPK(), w.result)
	}

	return nil
}

func (w *requestSave) conditional(app App, data map[string]any) error {
	pending := w.record.pendingModifiers(app, nil)
	conditions, replaced, current, err := w.conditions(app, data, pending)
	if err != nil {
		return err
	}
	if !current {
		return w.app.writeChecked(app, w.locked)
	}

	var row *Record
	write := func(a App) ([]recordReference, error) {
		row, err = w.update(a, data, conditions...)
		if err != nil || row == nil {
			return nil, err
		}
		return w.references(data, replaced), nil
	}
	if len(w.references(data, replaced)) == 0 {
		_, err = write(app)
	} else {
		err = w.app.writeChecked(app, write)
	}
	if err != nil {
		return err
	}
	if row != nil {
		w.done(data, replaced, map[string]any{}, row, w.record.takenOps(app, allOps(pending), nil))
		return nil
	}
	if len(conditions) == 0 {
		w.result = &recordWrite{missing: true}
		return nil
	}

	return w.app.writeChecked(app, w.locked)
}

// locked applies the changes to the locked stored record.
//
// The instance isn't modified, the values of others are loaded only after the
// commit (see loader).
func (w *requestSave) locked(txApp App) ([]recordReference, error) {
	id := dbx.HashExp{idColumn: w.model.LastSavedPK()}

	row, err := scanRecord(w.record.collection, txApp.NonconcurrentDB().
		Select("*").From(w.model.TableName()).AndWhere(id).PostFragment("FOR NO KEY UPDATE").Build())
	if err != nil {
		return nil, err
	}
	if row == nil {
		w.result = &recordWrite{missing: true}
		return nil, nil
	}

	data, err := w.lockedData(txApp, row)
	if err != nil {
		return nil, err
	}

	applied, err := w.appliedOps(txApp)
	if err != nil {
		return nil, err
	}

	target, replaced, derived, ops, err := w.replay(txApp, row, data, applied)
	if err != nil {
		return nil, err
	}

	if err := w.record.refuseUnknown(ops); err != nil {
		return nil, err
	}
	if err := w.check(txApp, row, target, data, ops); err != nil {
		return nil, err
	}

	ops = w.record.takenOps(txApp, ops, w.others)
	if stored, err := w.store(txApp, data, replaced, derived, ops); err != nil || !stored {
		return nil, err
	}

	// the row is locked, its values are the stored ones
	return w.references(data, fieldValues(row)), nil
}

// store writes data to the locked row and registers the write. It returns false
// if nothing was written, eg. suppressed by a trigger.
func (w *requestSave) store(txApp App, data, replaced, derived map[string]any, ops []*patchOpID) (bool, error) {
	updated, err := w.update(txApp, data)
	if err != nil {
		return false, err
	}
	if updated == nil {
		w.result = &recordWrite{missing: true}
		return false, nil
	}
	w.done(data, replaced, derived, updated, ops)
	if err := w.record.markSharedWrite(txApp, w.model.TableName(), w.model.LastSavedPK(), w.result); err != nil {
		return false, err
	}
	if w.shared {
		w.record.registerOps(w.result.writer, ops)
	}

	return true, nil
}

// lockedData returns the columns to write on the locked row.
func (w *requestSave) lockedData(txApp App, row *Record) (map[string]any, error) {
	if w.claimed {
		original := w.record.Original()
		for _, name := range w.record.arm.require {
			if !areValuesEqual(row.GetRaw(name), original.GetRaw(name)) {
				return nil, ErrRecordChanged
			}
		}
	}

	others, err := w.record.copyStores(txApp, rowValues(row))
	if err != nil {
		return nil, err
	}
	w.others = others

	data, err := w.export(txApp, others)
	if err != nil {
		return nil, err
	}

	if w.record.writesIdentity(data) && row.TokenKey() != w.record.loginKey.expected(txApp) {
		return nil, ErrRecordChanged
	}
	if w.record.changesCredentials(data) {
		w.record.resolveCredentials(txApp, data, &storedCredentials{
			row.Email(), row.GetString(FieldNamePassword + ":hash"), row.TokenKey(),
		}, others)
	}
	if w.record.writesIdentity(data) {
		w.record.resolveGuarded(txApp, data, others, &storedCredentials{
			row.Email(), row.GetString(FieldNamePassword + ":hash"), row.TokenKey(),
		})
	}
	return data, nil
}

// check runs the rule check of the request for a write that stores one of its
// modifiers, and for the first write of a file change on a row that no longer
// has the base files (the required columns are compared by lockedData).
func (w *requestSave) check(txApp App, row, target *Record, data map[string]any, ops []*patchOpID) error {
	arm := w.record.arm
	if arm == nil || arm.check == nil {
		return nil
	}

	firstFileChange := w.claimed && w.writesOtherFiles(txApp, row, data)
	if !arm.appliesBound(ops) && !firstFileChange {
		return nil
	}

	return arm.check(txApp, row, target)
}

// writesOtherFiles reports whether data writes a file column whose row value
// isn't the base one.
func (w *requestSave) writesOtherFiles(app App, row *Record, data map[string]any) bool {
	for _, field := range w.record.collection.Fields {
		name := field.GetName()
		if _, ok := field.(*FileField); !ok {
			continue
		}
		if _, written := data[name]; !written {
			continue
		}
		if base, _ := w.record.baseOf(app, name); !sameValue(field, row.GetRaw(name), base.stored) {
			return true
		}
	}

	return false
}
