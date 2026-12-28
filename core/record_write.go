package core

// ruxbase: armed record updates, which keep the concurrent changes of others.
//
// The first write of an armed record (see [ArmRecordWrite]) stores only the
// columns that differ from the loaded ones. The columns derived from the loaded
// state (modifiers, files and [RequireUnchanged]) are written on condition that
// the loaded value is still the stored one, otherwise the row is locked and the
// change is applied to the stored value.

import (
	"errors"
	"maps"
	"slices"
	"sync/atomic"

	"ganigeorgiev.com/pocketbase/dbx"
	validation "ganigeorgiev.com/pocketbase/ozzo-validation/v4"
	"github.com/AbdullahZaher/ruxbase/tools/filesystem"
	"github.com/AbdullahZaher/ruxbase/tools/list"
)

// ErrRecordChanged is returned when a column protected with
// [RequireUnchanged] has another stored value.
var ErrRecordChanged = errors.New("the record changed during the request")

// recordWrite is the result of an armed write.
type recordWrite struct {
	missing  bool           // the record no longer exists
	columns  map[string]any // the written values
	replaced map[string]any // the stored values that the derived columns replaced
	derived  map[string]any // written values that differ from the instance ones
	row      *Record        // the stored record after the write
}

type armedWrite struct {
	app      *BaseApp
	model    Model
	record   *Record
	validate bool
	result   *recordWrite
	writeApp App
	shared   bool // see record_write_shared.go
	plain    bool // a plain write, only its modifiers are replayed
}

func (app *BaseApp) updateArmedRecord(writeApp App, model Model, record *Record, validate, shared bool) error {
	w := &armedWrite{app: app, model: model, record: record, validate: validate, writeApp: writeApp, shared: shared}

	write := func(int) error {
		w.result = nil
		if w.shared {
			return w.app.writeChecked(writeApp, w.locked)
		}
		return w.fast(writeApp)
	}

	var err error
	if shared && writeApp.IsTransactional() {
		err = write(1) // a retry in the caller's transaction would keep its locks
	} else {
		err = baseLockRetry(write, defaultMaxLockRetries)
	}
	if err != nil {
		record.arm.spent.Store(false)
		return err
	}

	record.markSaved()
	record.lastWrite = w.result
	w.finish(writeApp, w.result)
	record.settleIdentity(writeApp, w.result.columns)
	record.noteStoredIdentity(writeApp, w.result.stored())

	return nil
}

// export returns the columns that differ from the loaded ones.
func (w *armedWrite) export(app App) (map[string]any, error) {
	data, err := w.model.(DBExporter).DBExport(app)
	if err != nil {
		return nil, err
	}

	// note: disallowed for consistency with dbx.ModelQuery.Update()
	if data[idColumn] != w.model.LastSavedPK() {
		return nil, errors.New("primary key change is not allowed")
	}

	loaded, err := w.record.Original().dbExport()
	if err != nil {
		return nil, err
	}
	for name, value := range data {
		if old, ok := loaded[name]; ok && name != idColumn && areValuesEqual(value, old) {
			delete(data, name)
		}
	}

	// a modifier is written even if it doesn't change the loaded value
	if len(w.record.modifiers) > 0 {
		all, err := w.record.dbExport()
		if err != nil {
			return nil, err
		}
		for name := range w.record.modifiers {
			data[name] = all[name]
		}
	}

	w.record.omitUnchangedIdentity(data)
	w.record.omitStoredIdentity(app, data)

	return data, nil
}

// fast writes with a single statement, on condition that the values from
// which the written ones were derived are still the stored ones.
func (w *armedWrite) fast(app App) error {
	data, err := w.export(app)
	if err != nil {
		return err
	}
	if w.record.changesCredentials(data) {
		write := func(txApp App) error { return w.conditional(txApp, data) }
		return writeCredentialsChecked(app, w.record, w.model, data, write, func() map[string]any {
			return w.result.stored()
		})
	}

	return w.conditional(app, data)
}

func (w *armedWrite) conditional(app App, data map[string]any) error {
	conditions, replaced, err := w.conditions(data)
	if err != nil {
		return err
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
		w.done(data, replaced, map[string]any{}, row)
		return nil
	}
	if len(conditions) == 0 {
		w.result = &recordWrite{missing: true}
		return nil
	}

	return w.app.writeChecked(app, w.locked)
}

func (w *armedWrite) conditions(data map[string]any) ([]dbx.Expression, map[string]any, error) {
	var result []dbx.Expression
	replaced := map[string]any{}
	original := w.record.Original()

	for _, field := range w.record.collection.Fields {
		name := field.GetName()
		_, written := data[name]
		_, isFile := field.(*FileField)

		var base any
		if modifier, ok := w.record.modifiers[name]; ok {
			base = modifier.base
		} else if (written && isFile) || slices.Contains(w.record.arm.require, name) {
			base = original.GetRaw(name)
		} else {
			continue
		}

		param, err := driverValueOf(w.record.collection, field, base)
		if err != nil {
			return nil, nil, err
		}

		key := "__cas_" + name
		result = append(result, dbx.NewExp("[["+name+"]] IS NOT DISTINCT FROM {:"+key+"}", dbx.Params{key: param}))
		replaced[name] = base
	}

	// see record_login_key.go
	if w.record.writesIdentity(data) {
		result = append(result, dbx.NewExp("[["+FieldNameTokenKey+"]] = {:__loginKey}",
			dbx.Params{"__loginKey": w.record.loginKey.expected(w.writeApp)}))
	}

	return result, replaced, nil
}

func driverValueOf(collection *Collection, field Field, raw any) (any, error) {
	f, ok := field.(DriverValuer)
	if !ok {
		return raw, nil
	}

	tmp := NewRecord(collection)
	tmp.SetRaw(field.GetName(), raw)

	return f.DriverValue(tmp)
}

// update returns the updated row, or nil if no row matched.
func (w *armedWrite) update(app App, data map[string]any, conditions ...dbx.Expression) (*Record, error) {
	data = maps.Clone(data)
	if len(data) == 0 { // every change was left out, a statement needs a column
		data[idColumn] = w.model.LastSavedPK()
	}

	// see updateRecordRow: the id in the SET list would block the new references
	if w.record.collection.IsTenantScoped() && len(data) > 1 {
		delete(data, idColumn)
	}

	// only the email that the instance knows gets verified
	if v, ok := data[FieldNameVerified]; ok && w.record.collection.IsAuth() && w.record.Verified() {
		if _, ok := data[FieldNameEmail]; !ok {
			data[FieldNameVerified] = dbx.NewExp(
				"CASE WHEN [[email]] = {:__knownEmail} THEN {:__verified} ELSE [[verified]] END",
				dbx.Params{"__knownEmail": w.record.Email(), "__verified": v},
			)
		}
	}

	where := dbx.And(append([]dbx.Expression{dbx.HashExp{idColumn: w.model.LastSavedPK()}}, conditions...)...)

	db := app.NonconcurrentDB()
	q := db.Update(w.model.TableName(), data, where)

	return scanRecord(w.record.collection, db.NewQuery(q.SQL()+" RETURNING *").Bind(q.Params()))
}

// scanRecord returns the first row of the query, or nil if there is none.
//
// Unlike dbx.Query.One it doesn't drop the errors that follow the row, eg.
// of the commit of the statement.
func scanRecord(collection *Collection, q *dbx.Query) (*Record, error) {
	rows, err := q.Rows()
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	var result dbx.NullStringMap
	for rows.Next() {
		result = dbx.NullStringMap{}
		if err := rows.ScanMap(result); err != nil {
			return nil, err
		}
	}
	if err := rows.Err(); err != nil || result == nil {
		return nil, err
	}

	return newRecordFromNullStringMap(collection, result)
}

// locked applies the changes to the locked stored record.
//
// The instance isn't modified, the values of others are loaded only after the
// commit (see loadCommittedRow).
func (w *armedWrite) locked(txApp App) ([]recordReference, error) {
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

	original := w.record.Original()
	for _, name := range w.record.arm.require {
		if !areValuesEqual(row.GetRaw(name), original.GetRaw(name)) {
			return nil, ErrRecordChanged
		}
	}

	data, err := w.export(txApp)
	if err != nil {
		return nil, err
	}

	if w.record.writesIdentity(data) && row.TokenKey() != w.record.loginKey.expected(txApp) {
		return nil, ErrRecordChanged
	}
	if w.record.changesCredentials(data) {
		w.record.resolveCredentials(txApp, data, &storedCredentials{
			row.Email(), row.GetString(FieldNamePassword + ":hash"), row.TokenKey(),
		})
	}

	var applied map[*patchOpID]bool
	if w.shared {
		if applied, err = w.record.appliedOps(txApp); err != nil {
			return nil, err
		}
	}

	target, replaced, derived, ops, err := w.replay(txApp, row, data, applied)
	if err != nil {
		return nil, err
	}

	// a shared write that applies no modifier of the request isn't checked
	if check := w.record.arm.check; check != nil && (!w.shared || w.record.arm.appliesBound(ops)) {
		if err := check(txApp, row, target); err != nil {
			return nil, err
		}
	}

	updated, err := w.update(txApp, data)
	if err != nil {
		return nil, err
	}
	if updated == nil { // eg. suppressed by a trigger
		w.result = &recordWrite{missing: true}
		return nil, nil
	}
	w.done(data, replaced, derived, updated)
	w.record.markSharedWrite(txApp, data)
	if w.shared {
		if err := w.record.registerOps(txApp, w.model.TableName(), w.model.LastSavedPK(), ops); err != nil {
			return nil, err
		}
	}

	// the row is locked, its values are the stored ones
	return w.references(data, fieldValues(row)), nil
}

func fieldValues(record *Record) map[string]any {
	values := map[string]any{}
	for _, field := range record.collection.Fields {
		values[field.GetName()] = record.GetRaw(field.GetName())
	}

	return values
}

// replay applies the changes on top of the stored row and sets the derived
// values in data. The modifier operations in applied are already stored, a
// column without other ones is removed from data. ops are the applied ones.
func (w *armedWrite) replay(txApp App, row *Record, data map[string]any, applied map[*patchOpID]bool) (target *Record, replaced, derived map[string]any, ops []*patchOpID, err error) {
	target = row.Clone()
	replaced, derived = map[string]any{}, map[string]any{}
	var fields []Field

	for _, field := range w.record.collection.Fields {
		name := field.GetName()
		if _, written := data[name]; !written {
			continue
		}

		file, isFile := field.(*FileField)
		modifier, isModified := w.record.modifiers[name]
		if isModified {
			pending, ids := modifier.pending(applied)
			if len(pending) == 0 {
				delete(data, name) // keeps the stored value
				continue
			}
			for _, op := range pending {
				target.SetIfFieldExists(op.Key, op.Value)
			}
			ops = append(ops, ids...)
		} else {
			target.SetRaw(name, w.record.GetRaw(name))
		}
		if isFile && (isModified || !w.plain) {
			target.SetRaw(name, file.pruneRemoved(target.GetRaw(name), row.GetRaw(name), w.record.GetRaw(name)))
		}

		if isModified || (isFile && !w.plain) {
			fields = append(fields, field)
			replaced[name] = row.GetRaw(name)
			if !sameValue(field, w.record.GetRaw(name), target.GetRaw(name)) {
				derived[name] = target.GetRaw(name)
			}
		}
	}

	errs := validation.Errors{}
	for _, field := range fields {
		name := field.GetName()
		if w.validate {
			if err := field.ValidateValue(txApp, target); err != nil {
				errs[name] = err
			}
		}
		if data[name], err = driverValueOf(w.record.collection, field, target.GetRaw(name)); err != nil {
			return nil, nil, nil, nil, err
		}
	}
	if len(errs) > 0 {
		return nil, nil, nil, nil, errs
	}

	return target, replaced, derived, ops, nil
}

// pruneRemoved drops the names of the files that are no longer stored and the
// uploads that aren't part of the instance value (they weren't uploaded).
func (f *FileField) pruneRemoved(value, stored, instance any) any {
	names := f.toSliceValue(stored)
	uploads := f.extractUploadableFiles(f.toSliceValue(instance))

	return f.normalizeValue(slices.DeleteFunc(f.toSliceValue(value), func(v any) bool {
		if upload, ok := v.(*filesystem.File); ok {
			return !slices.Contains(uploads, upload)
		}
		return len(f.excludeFiles([]any{v}, names)) > 0
	}))
}

func (w *armedWrite) done(data, replaced, derived map[string]any, row *Record) {
	// the stored value was kept, see update
	if _, ok := data[FieldNameVerified]; ok && w.record.collection.IsAuth() && row.Verified() != w.record.Verified() {
		derived[FieldNameVerified] = row.GetRaw(FieldNameVerified)
	}

	w.result = &recordWrite{columns: data, replaced: replaced, derived: derived, row: row}
}

// stored returns the written values as the row has them.
func (r *recordWrite) stored() map[string]any {
	if r == nil || r.missing {
		return nil
	}
	values := maps.Clone(r.columns)
	// the stored value was kept, see update
	if verified, ok := r.derived[FieldNameVerified]; ok {
		values[FieldNameVerified] = verified
	}

	return values
}

// references returns the relation ids that the written data adds (nil for a
// save without validations). stored has the values that the writing statement
// proved to be the stored ones, the other written relations are new.
func (w *armedWrite) references(data, stored map[string]any) []recordReference {
	if !w.validate {
		return nil
	}

	var result []recordReference
	for _, field := range w.record.collection.Fields {
		f, ok := field.(*RelationField)
		if !ok {
			continue
		}
		known := list.ToUniqueStringSlice(stored[f.Name])
		for _, id := range list.ToUniqueStringSlice(data[f.Name]) {
			if !slices.Contains(known, id) {
				result = append(result, recordReference{
					collectionId: w.record.collection.Id,
					recordId:     w.record.Id,
					fieldId:      f.Id,
					fieldName:    f.Name,
					parentId:     id,
					parentColl:   f.CollectionId,
				})
			}
		}
	}

	return result
}

// finish puts the written values in the record and loads the
// values of others once the write is committed. A rollback restores both.
func (w *armedWrite) finish(app App, result *recordWrite) {
	record, arm := w.record, w.record.arm

	load := record.loader(result)
	write := record.setStored(app, result.derived)

	if !app.IsTransactional() {
		record.undone = nil
		load()
		return
	}

	undone := new(atomic.Bool)
	record.undone = undone

	app.TxInfo().OnComplete(func(txErr error) error {
		if txErr == nil {
			load()
			return nil
		}
		if write != nil {
			write.rolledBack.Store(true) // before the arm is released
		}
		undone.Store(true)
		arm.spent.Store(false)
		return nil
	})
}

// setStored puts the stored values of the written columns in the record. In a
// transaction the returned value restores them on rollback.
func (m *Record) setStored(app App, derived map[string]any) *derivedWrite {
	previous := map[string]any{}
	for name, value := range derived {
		previous[name] = m.GetRaw(name)
		if file, ok := m.collection.Fields.GetByName(name).(*FileField); ok {
			previous[name] = file.names(previous[name])
		}
		m.data.Set(name, value) // keeps the modifiers for a rollback
	}

	if !app.IsTransactional() || len(derived) == 0 {
		return nil
	}

	write := &derivedWrite{derived: derived, previous: previous}
	m.setDerived(write)

	return write
}

// loader returns a func that shows the stored values of the columns that the
// write didn't store, so that the success hooks, the realtime events and the
// response have the current state.
//
// It skips the columns that were changed meanwhile and does nothing if the
// record was saved or loaded again.
func (m *Record) loader(result *recordWrite) func() {
	if result.missing {
		return func() {}
	}

	epoch := m.epoch
	current := map[string]any{}
	for _, field := range m.collection.Fields {
		name := field.GetName()
		// a login never gets the key of others, its token stays invalid
		if m.loginKey != nil && name == FieldNameTokenKey {
			continue
		}
		if _, written := result.columns[name]; !written && name != idColumn {
			current[name] = m.GetRaw(name)
		}
	}

	return func() {
		if m.epoch > epoch {
			return
		}
		for _, field := range m.collection.Fields {
			name := field.GetName()
			value, ok := current[name]
			if ok && sameValue(field, m.GetRaw(name), value) && !sameValue(field, value, result.row.GetRaw(name)) {
				m.data.Set(name, result.row.GetRaw(name))
				if m.keepsIdentity() && slices.Contains(loginIdentityFields, name) {
					m.setCommittedBase(map[string]any{name: identityValue(result.row.GetRaw(name))})
				}
			}
		}
	}
}

// markSaved is called after each successful update of the record.
func (m *Record) markSaved() {
	m.saved = true
	m.epoch++
}

// refreshTokenKeyOnArmedSave refreshes the key if the password or the email
// differs from the loaded or the stored one, also if the stored key changed.
func (m *Record) refreshTokenKeyOnArmedSave(stored *Record) {
	const hash = FieldNamePassword + ":hash"

	original := m.Original()
	key := m.TokenKey()
	keyUntouched := key == stored.TokenKey() || key == original.TokenKey()
	pwChanged := m.GetString(hash) != stored.GetString(hash) || m.GetString(hash) != original.GetString(hash)
	emailChanged := m.Email() != stored.Email() || m.Email() != original.Email()

	if keyUntouched && (pwChanged || emailChanged) {
		m.RefreshTokenKey()
	}
}

// needsNewTokenKey reports whether a save with IgnoreUnchangedFields changes
// the password while the loaded token key is no longer the stored one, in which
// case the key has to be refreshed as for any other password change.
func (m *Record) needsNewTokenKey(stored *Record) bool {
	const hash = FieldNamePassword + ":hash"

	original := m.Original()

	return m.ignoreUnchangedFields &&
		m.TokenKey() == original.TokenKey() && m.TokenKey() != stored.TokenKey() &&
		m.GetString(hash) != original.GetString(hash) && m.GetString(hash) != stored.GetString(hash)
}
