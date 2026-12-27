package core

// ruxbase: record writes that don't orphan relations

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"

	"ganigeorgiev.com/pocketbase/dbx"
	validation "ganigeorgiev.com/pocketbase/ozzo-validation/v4"
	"github.com/AbdullahZaher/ruxbase/tools/dbutils"
	"github.com/AbdullahZaher/ruxbase/tools/list"
	"github.com/spf13/cast"
)

// writableRecord returns the record of a model that is saved through its DBExport.
func writableRecord(model Model) (*Record, bool) {
	if _, ok := model.(DBExporter); !ok {
		return nil, false
	}

	event, ok := newRecordEventFromModelEvent(&ModelEvent{Model: model})
	if !ok || event.Record == nil {
		return nil, false
	}

	return event.Record, true
}

// retryOutsideTx retries the transient errors of op unless the app is already
// in a transaction (the statements of an aborted transaction can't be retried).
func retryOutsideTx(app App, op func() error) error {
	if app.IsTransactional() {
		return op()
	}

	return baseLockRetry(func(int) error {
		return op()
	}, defaultMaxLockRetries)
}

func (app *BaseApp) insertRecord(writeApp App, model Model, record *Record, withValidations bool) error {
	return retryOutsideTx(writeApp, func() error {
		data, err := model.(DBExporter).DBExport(writeApp)
		if err != nil {
			return err
		}

		// manually add the id to the data if missing
		if _, ok := data[idColumn]; !ok {
			data[idColumn] = model.PK()
		}
		if cast.ToString(data[idColumn]) == "" {
			return errors.New("empty primary key is not allowed when using the DBExporter interface")
		}

		return app.writeWithRelations(writeApp, record, data, withValidations, func(a App) error {
			_, err := a.NonconcurrentDB().Insert(model.TableName(), data).Execute()
			return err
		})
	})
}

func (app *BaseApp) writeFullRow(writeApp App, model Model, record *Record, withValidations bool) error {
	return retryOutsideTx(writeApp, func() error {
		data, err := model.(DBExporter).DBExport(writeApp)
		if err != nil {
			return err
		}

		// note: for now disallow primary key change for consistency with dbx.ModelQuery.Update()
		if data[idColumn] != model.LastSavedPK() {
			return errors.New("primary key change is not allowed")
		}

		// the id in the SET list would make the BEFORE UPDATE triggers lock the
		// row against the inserts of its children
		if len(data) > 1 {
			delete(data, idColumn)
		}

		return app.writeWithRelations(writeApp, record, data, withValidations, func(a App) error {
			return app.updateRow(a, model, record.collection, data)
		})
	})
}

// updateRow writes data to the row of model.
//
// The BEFORE UPDATE trigger of a tenant scoped table makes PostgreSQL choose
// the row lock by the SET list: a key column in it locks the row against new
// references, also when its value doesn't change. The unchanged key columns are
// therefore left out, after locking the row so that they can't change meanwhile.
func (app *BaseApp) updateRow(writeApp App, model Model, collection *Collection, data map[string]any) error {
	update := func(a App, set map[string]any) error {
		_, err := a.NonconcurrentDB().Update(model.TableName(), set, dbx.HashExp{
			idColumn: model.LastSavedPK(),
		}).Execute()
		return err
	}

	keys := keyColumns(collection, data)
	if !collection.IsTenantScoped() || len(keys) == 0 {
		return update(writeApp, data)
	}

	return writeApp.RunInTransaction(func(txApp App) error {
		unchanged, err := app.lockUnchangedColumns(txApp, model, data, keys)
		if err != nil {
			return err
		}

		set := maps.Clone(data)
		for _, name := range unchanged {
			delete(set, name)
		}
		if len(set) == 0 {
			return nil // the locked row already has all values
		}

		return update(txApp, set)
	})
}

// keyColumns returns the columns of data that are a key of the table for the
// row locks: the id and the columns of the unique indexes without expressions
// and WHERE clause.
func keyColumns(collection *Collection, data map[string]any) []string {
	names := []string{idColumn}

	for _, raw := range collection.Indexes {
		index := dbutils.ParseIndex(raw)

		isExpr := slices.ContainsFunc(index.Columns, func(c dbutils.IndexColumn) bool {
			return strings.ContainsAny(c.Name, "( ") || strings.EqualFold(c.Collate, "nocase")
		})
		if !index.Unique || index.Where != "" || isExpr {
			continue
		}

		for _, column := range index.Columns {
			names = append(names, column.Name)
		}
	}

	slices.Sort(names)

	return slices.DeleteFunc(slices.Compact(names), func(name string) bool {
		_, ok := data[name]
		return !ok
	})
}

// lockUnchangedColumns locks the row of model and returns the columns whose
// stored value equals the one in data (none if the row doesn't exist).
func (app *BaseApp) lockUnchangedColumns(txApp App, model Model, data map[string]any, columns []string) ([]string, error) {
	db := txApp.NonconcurrentDB()

	params := dbx.Params{"pk": model.LastSavedPK()}
	selects := make([]string, len(columns))
	for i, name := range columns {
		param := fmt.Sprintf("v%d", i)
		params[param] = data[name]
		// compared by the database, with the type of the column
		selects[i] = fmt.Sprintf("%s IS NOT DISTINCT FROM {:%s} AS %s",
			db.QuoteSimpleColumnName(name), param, db.QuoteSimpleColumnName(name))
	}

	ctx, cancel := context.WithTimeout(txApp.Context(), app.config.QueryTimeout)
	defer cancel()

	rows, err := allRows(db.NewQuery(fmt.Sprintf(
		"SELECT %s FROM %s WHERE %s={:pk} FOR NO KEY UPDATE",
		strings.Join(selects, ", "),
		db.QuoteSimpleTableName(model.TableName()),
		db.QuoteSimpleColumnName(idColumn),
	)).Bind(params).WithContext(ctx))
	if err != nil || len(rows) == 0 {
		return nil, err
	}

	return slices.DeleteFunc(slices.Clone(columns), func(name string) bool {
		same, _ := strconv.ParseBool(rows[0][name].String)
		return !same
	}), nil
}

// writeWithRelations runs write. With validations, the related records of data
// are locked first and must exist, in the same transaction as the write.
func (app *BaseApp) writeWithRelations(
	writeApp App,
	record *Record,
	data map[string]any,
	withValidations bool,
	write func(a App) error,
) error {
	var related relationIds
	if withValidations {
		related = record.relationIds(data)
	}
	if len(related) == 0 {
		return write(writeApp)
	}

	return writeApp.RunInTransaction(func(txApp App) error {
		locked, err := app.lockRelatedRecords(txApp, record.collection, related)
		if err != nil {
			return err
		}
		if err := record.checkLockedRelations(data, locked); err != nil {
			return err
		}
		return write(txApp)
	})
}

// allRows reads all result rows (dbx.Query.All drops the errors that the
// database reports after the first row).
func allRows(query *dbx.Query) ([]dbx.NullStringMap, error) {
	rows, err := query.Rows()
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	var result []dbx.NullStringMap
	for rows.Next() {
		row := dbx.NullStringMap{}
		if err := rows.ScanMap(row); err != nil {
			return nil, err
		}
		result = append(result, row)
	}

	return result, rows.Err()
}

// relationIds are record ids grouped by their collection id.
type relationIds map[string][]string

// relationIds returns the related records that must exist after writing data.
func (m *Record) relationIds(data map[string]any) relationIds {
	result := relationIds{}

	for _, field := range m.collection.Fields {
		f, ok := field.(*RelationField)
		if !ok {
			continue
		}
		if _, ok := data[f.Name]; !ok {
			continue
		}

		if ids := list.ToUniqueStringSlice(m.GetRaw(f.Name)); len(ids) > 0 {
			result[f.CollectionId] = append(result[f.CollectionId], ids...)
		}
	}

	return result
}

// lockRelatedRecords locks the existing related records against deletion
// (in a fixed order to avoid deadlocks) and returns their ids.
func (app *BaseApp) lockRelatedRecords(txApp App, collection *Collection, related relationIds) (map[string]map[string]bool, error) {
	result := make(map[string]map[string]bool, len(related))

	for _, collectionId := range slices.Sorted(maps.Keys(related)) {
		parent, err := txApp.FindCachedCollectionByNameOrId(collectionId)
		if err != nil {
			return nil, err
		}

		ids := slices.Clone(related[collectionId])
		slices.Sort(ids)
		ids = slices.Compact(ids)

		ctx, cancel := context.WithTimeout(txApp.Context(), app.config.QueryTimeout)
		rows, err := allRows(txApp.NonconcurrentDB().Select(idColumn).
			From(parent.Name).
			AndWhere(dbx.In(idColumn, list.ToInterfaceSlice(ids)...)).
			OrderBy(idColumn).
			PostFragment("FOR KEY SHARE").
			WithContext(ctx).
			Build())
		cancel()
		if err != nil {
			return nil, err
		}

		locked := make(map[string]bool, len(rows))
		for _, row := range rows {
			locked[row[idColumn].String] = true
		}
		result[collectionId] = locked
	}

	return result, nil
}

// checkLockedRelations reports the written relations to records that aren't locked.
func (m *Record) checkLockedRelations(data map[string]any, locked map[string]map[string]bool) error {
	errs := validation.Errors{}

	for _, field := range m.collection.Fields {
		f, ok := field.(*RelationField)
		if !ok {
			continue
		}
		if _, ok := data[f.Name]; !ok {
			continue
		}

		for _, id := range list.ToUniqueStringSlice(m.GetRaw(f.Name)) {
			if !locked[f.CollectionId][id] {
				errs[f.Name] = validation.NewError("validation_missing_rel_records", "Failed to find all relation records with the provided ids")
				break
			}
		}
	}

	if len(errs) > 0 {
		return errs
	}

	return nil
}
