package core

// ruxbase: the changes that a save of a request record writes (see record_write.go)

import (
	"errors"
	"maps"
	"slices"

	"ganigeorgiev.com/pocketbase/dbx"
	validation "ganigeorgiev.com/pocketbase/ozzo-validation/v4"
	"github.com/AbdullahZaher/ruxbase/tools/filesystem"
	"github.com/AbdullahZaher/ruxbase/tools/list"
	"github.com/AbdullahZaher/ruxbase/tools/store"
)

// export returns the columns that differ from their base.
func (w *requestSave) export(app App, others *copyStores) (map[string]any, error) {
	data, err := w.model.(DBExporter).DBExport(app)
	if err != nil {
		return nil, err
	}

	// note: disallowed for consistency with dbx.ModelQuery.Update()
	if data[idColumn] != w.model.LastSavedPK() {
		return nil, errors.New("primary key change is not allowed")
	}

	w.record.omitUnchangedIdentity(data)
	w.changes = w.record.omitBaseValues(app, data, others)

	// a modifier is written even if it doesn't change the base value
	if pending := w.record.pendingModifiers(app, others); len(pending) > 0 {
		all, err := w.record.dbExport()
		if err != nil {
			return nil, err
		}
		for name := range pending {
			data[name] = all[name]
		}
	}

	return data, nil
}

// conditions returns the values that must still be stored for data to be
// written as it is. current is false if a modified value of the instance wasn't
// computed from them, eg. after a rolled back save.
func (w *requestSave) conditions(app App, data map[string]any, pending map[string]fieldModifier) (result []dbx.Expression, replaced map[string]any, current bool, err error) {
	replaced = map[string]any{}

	for _, field := range w.record.collection.Fields {
		name := field.GetName()
		base, known := w.record.baseOf(app, name)
		_, written := data[name]
		_, isFile := field.(*FileField)

		var value any
		if modifier, ok := pending[name]; ok {
			value = modifier.base
			if known {
				value = base.stored
			}
			modifier.base = value
			if !sameValue(field, w.record.GetRaw(name), w.record.applyOps(name, modifier)) {
				return nil, nil, false, nil
			}
		} else if written && isFile {
			value = base.stored
		} else if w.claimed && slices.Contains(w.record.arm.require, name) {
			value = w.record.Original().GetRaw(name)
		} else {
			continue
		}

		param, err := driverValueOf(w.record.collection, field, value)
		if err != nil {
			return nil, nil, false, err
		}

		key := "__cas_" + name
		result = append(result, dbx.NewExp("[["+name+"]] IS NOT DISTINCT FROM {:"+key+"}", dbx.Params{key: param}))
		replaced[name] = value
	}

	// see record_login_key.go
	if w.record.writesIdentity(data) {
		result = append(result, dbx.NewExp("[["+FieldNameTokenKey+"]] = {:__loginKey}",
			dbx.Params{"__loginKey": w.record.loginKey.expected(w.writeApp)}))
	}

	return result, replaced, true, nil
}

func driverValueOf(collection *Collection, field Field, raw any) (any, error) {
	f, ok := field.(DriverValuer)
	if !ok {
		return raw, nil
	}

	// not NewRecord, which prepares every field
	tmp := &Record{
		collection:   collection,
		data:         store.New(map[string]any{field.GetName(): raw}),
		originalData: map[string]any{},
	}

	return f.DriverValue(tmp)
}

// update returns the updated row, or nil if no row matched.
func (w *requestSave) update(app App, data map[string]any, conditions ...dbx.Expression) (*Record, error) {
	data = maps.Clone(data)
	data = w.record.pairedVerified(data)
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
	ops := w.record.opsIn(app, data, w.others)
	row, writer, err := scanWritten(w.record.collection, db.NewQuery(q.SQL()+returningWriter).Bind(q.Params()))
	w.writer = writer
	if err != nil || row != nil {
		trackOutcome(app, ops, err)
	}

	return row, err
}

// returningWriter returns the row with its writer, under names that no field
// can have.
const returningWriter = ` RETURNING *, xmin::text AS "@xmin", pg_current_xact_id()::text AS "@xact"`

// pairedVerified returns data with the verified state of the instance for a
// request record that writes another address than the stored one and left the
// state out, eg. a guarded one that didn't change it.
func (m *Record) pairedVerified(data map[string]any) map[string]any {
	email, written := data[FieldNameEmail]
	if _, ok := data[FieldNameVerified]; ok || !written || !m.collection.IsAuth() || !m.isRequestRecord() {
		return data
	}

	result := maps.Clone(data)
	result[FieldNameVerified] = dbx.NewExp(
		"CASE WHEN [[email]] = {:__newEmail} THEN [[verified]] ELSE {:__newVerified} END",
		dbx.Params{"__newEmail": email, "__newVerified": m.Verified()},
	)

	return result
}

// scanRecord returns the first row of the query, or nil if there is none.
//
// Unlike dbx.Query.One it doesn't drop the errors that follow the row, eg.
// of the commit of the statement.
func scanRecord(collection *Collection, q *dbx.Query) (*Record, error) {
	result, err := scanRow(q)
	if err != nil || result == nil {
		return nil, err
	}

	return newRecordFromNullStringMap(collection, result)
}

// scanWritten scans the row of a statement that ends with [returningWriter].
func scanWritten(collection *Collection, q *dbx.Query) (*Record, opWriter, error) {
	result, err := scanRow(q)
	if err != nil || result == nil {
		return nil, opWriter{}, err
	}
	writer := writtenBy(result["@xact"].String, result["@xmin"].String)
	delete(result, "@xact")
	delete(result, "@xmin")

	row, err := newRecordFromNullStringMap(collection, result)

	return row, writer, err
}

func scanRow(q *dbx.Query) (dbx.NullStringMap, error) {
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
	if err := rows.Err(); err != nil {
		return nil, err
	}

	return result, nil
}

func fieldValues(record *Record) map[string]any {
	values := map[string]any{}
	for _, field := range record.collection.Fields {
		values[field.GetName()] = record.GetRaw(field.GetName())
	}

	return values
}

// replayed are the columns that replay has derived from the stored row.
type replayed struct {
	fields   []Field
	replaced map[string]any
	derived  map[string]any
}

// replay applies the changes on top of the stored row and sets the derived
// values in data. The modifier operations in applied are already stored, a
// column with only such ones of others is removed from data. ops are the applied
// ones.
func (w *requestSave) replay(txApp App, row *Record, data map[string]any, applied map[*patchOpID]bool) (target *Record, replaced, derived map[string]any, ops []*patchOpID, err error) {
	target = row.Clone()
	own := w.record.ownOps(txApp)
	relative := w.record.relativeModifiers(txApp, w.others)
	r := &replayed{replaced: map[string]any{}, derived: map[string]any{}}

	for _, field := range w.record.collection.Fields {
		if _, written := data[field.GetName()]; written {
			ops = append(ops, w.replayColumn(r, field, row, target, data, relative, applied, own)...)
		}
	}

	if err := w.apply(txApp, r, target, data); err != nil {
		return nil, nil, nil, nil, err
	}

	return target, r.replaced, r.derived, ops, nil
}

// replayColumn puts the value to write in target and returns the applied
// modifier operations.
func (w *requestSave) replayColumn(
	r *replayed, field Field, row, target *Record, data map[string]any,
	relative map[string]fieldModifier, applied, own map[*patchOpID]bool,
) []*patchOpID {
	name := field.GetName()
	file, isFile := field.(*FileField)
	modifier, isModified := relative[name]

	var ids []*patchOpID
	if isModified {
		var pending []RecordPatchOp
		pending, ids = modifier.pending(applied)
		if _, unstored := modifier.pending(own); len(pending) == 0 && len(unstored) > 0 {
			delete(data, name) // another copy has stored them, keep the stored value
			return nil
		}
		isModified = len(pending) > 0
		for _, op := range pending {
			target.SetIfFieldExists(op.Key, op.Value)
		}
	}
	if !isModified {
		target.SetRaw(name, w.record.GetRaw(name))
	}
	if isFile && (isModified || !w.plain) {
		target.SetRaw(name, file.pruneRemoved(target.GetRaw(name), row.GetRaw(name), w.record.GetRaw(name), w.record.restorable))
	}
	if isModified || (isFile && !w.plain) {
		r.add(w.record, field, row, target)
	}

	return ids
}

func (r *replayed) add(record *Record, field Field, row, target *Record) {
	name := field.GetName()
	r.fields = append(r.fields, field)
	r.replaced[name] = row.GetRaw(name)
	if !sameValue(field, record.GetRaw(name), target.GetRaw(name)) {
		r.derived[name] = target.GetRaw(name)
	}
}

// apply validates the replayed columns and sets their values in data.
func (w *requestSave) apply(txApp App, r *replayed, target *Record, data map[string]any) error {
	errs := validation.Errors{}
	for _, field := range r.fields {
		name := field.GetName()
		if w.validate {
			if err := field.ValidateValue(txApp, target); err != nil {
				errs[name] = err
			}
		}
		value, err := driverValueOf(w.record.collection, field, target.GetRaw(name))
		if err != nil {
			return err
		}
		data[name] = value
	}
	if len(errs) > 0 {
		return errs
	}

	return nil
}

// pruneRemoved drops the names of the files that are no longer stored and the
// uploads that aren't part of the instance value (they weren't uploaded). The
// own uploads that no save has stored (see own) stay.
func (f *FileField) pruneRemoved(value, stored, instance any, own func(name string) bool) any {
	names := f.toSliceValue(stored)
	uploads := f.extractUploadableFiles(f.toSliceValue(instance))

	return f.normalizeValue(slices.DeleteFunc(f.toSliceValue(value), func(v any) bool {
		if upload, ok := v.(*filesystem.File); ok {
			return !slices.Contains(uploads, upload)
		}
		return len(f.excludeFiles([]any{v}, names)) > 0 && !own(f.getFileName(v))
	}))
}

func (w *requestSave) done(data, replaced, derived map[string]any, row *Record, ops []*patchOpID) {
	// the stored value was kept, see update
	if _, ok := data[FieldNameVerified]; ok && w.record.collection.IsAuth() && row.Verified() != w.record.Verified() {
		derived[FieldNameVerified] = row.GetRaw(FieldNameVerified)
	}

	w.result = &recordWrite{
		columns: data, replaced: replaced, derived: derived, row: row, ops: ops,
		changes: w.changes, seq: writeSeq.Add(1), writer: w.writer,
	}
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
func (w *requestSave) references(data, stored map[string]any) []recordReference {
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
