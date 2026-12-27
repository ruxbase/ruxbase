package core

// ruxbase: record writes that don't orphan relations

import (
	"context"
	"errors"
	"maps"
	"slices"

	"ganigeorgiev.com/pocketbase/dbx"
	validation "ganigeorgiev.com/pocketbase/ozzo-validation/v4"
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
			_, err := a.NonconcurrentDB().Update(model.TableName(), data, dbx.HashExp{
				idColumn: model.LastSavedPK(),
			}).Execute()
			return err
		})
	})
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
