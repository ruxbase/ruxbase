package core

// ruxbase: the write and the check of its references as a single statement

import (
	"fmt"
	"maps"
	"slices"
	"strings"

	"ganigeorgiev.com/pocketbase/dbx"
)

// The invalid numbers with which the statement of [executeWithReferences] fails.
const (
	referenceLockedMarker = "ruxbase_reference_not_locked"
	customTriggerMarker   = "ruxbase_reference_custom_trigger"
)

// customTriggerSQL matches the enabled AFTER insert and update triggers of the
// table, except the realtime capture of Ruxbase, which only inserts.
const customTriggerSQL = `EXISTS (SELECT 1 FROM pg_catalog.pg_trigger
	WHERE tgrelid = CAST({:ruxbase_table} AS regclass) AND tgname <> 'ruxbase_realtime_capture'
	AND tgenabled <> 'D' AND (tgtype & 66) = 0 AND (tgtype & 20) <> 0)`

func isMarkerError(err error, marker string) bool {
	return sqlState(err) == "22P02" && strings.Contains(err.Error(), marker)
}

// executeWithReferences writes and then locks the related records in one
// statement, which saves the round trips of a transaction. The count of the
// written rows is a condition of the locking reads, so the row locks and unique
// checks of the write, which can wait, always come first.
//
// The locking reads set the lock_timeout of the statement (see
// referenceLockTimeout) once all rows are written, so that the write doesn't run
// with it. The statement then fails with a lock timeout instead of waiting.
//
// AFTER triggers run at the end of the statement, when the records are already
// locked, so a table with custom ones can't be written this way.
func executeWithReferences(app App, table string, refs []recordReference, write *dbx.Query) (int64, error) {
	db := app.NonconcurrentDB()

	params := maps.Clone(write.Params())
	params["ruxbase_table"] = db.QuoteSimpleTableName(table)

	conditions, err := lockConditions(app, refs, params)
	if err != nil {
		return 0, err
	}

	var affected int64
	err = db.NewQuery("WITH ruxbase_write AS (" + write.SQL() + " RETURNING 1) " +
		"SELECT CAST(CASE WHEN (SELECT count(*) FROM ruxbase_write) = 0 THEN '0' " +
		"WHEN " + customTriggerSQL + " THEN '" + customTriggerMarker + "' " +
		"WHEN " + conditions + " THEN (SELECT count(*) FROM ruxbase_write)::text " +
		"ELSE '" + referenceLockedMarker + "' END AS bigint)").
		Bind(params).Row(&affected)

	return affected, err
}

// lockConditions returns the condition that all related records are locked and
// adds its parameters to params.
func lockConditions(app App, refs []recordReference, params dbx.Params) (string, error) {
	db := app.NonconcurrentDB()
	byParent := idsByParent(refs)

	conditions := make([]string, 0, len(byParent))
	for _, collectionId := range slices.Sorted(maps.Keys(byParent)) {
		parent, err := app.FindCachedCollectionByNameOrId(collectionId)
		if err != nil {
			return "", err
		}

		ids := slices.Sorted(maps.Keys(byParent[collectionId]))
		names := make([]string, len(ids))
		for i, id := range ids {
			name := fmt.Sprintf("ruxbase_ref_%d_%d", len(conditions), i)
			names[i], params[name] = "{:"+name+"}", id
		}

		conditions = append(conditions, fmt.Sprintf(
			// CASE, because the order of the conditions of WHERE isn't guaranteed
			"(SELECT count(*) FROM (SELECT 1 FROM %s WHERE (CASE WHEN (SELECT count(*) FROM ruxbase_write) > 0 "+
				"THEN set_config('lock_timeout', '%s', true) END) IS NOT NULL AND %s IN (%s) FOR KEY SHARE SKIP LOCKED) l) = %d",
			db.QuoteSimpleTableName(parent.Name), referenceLockTimeoutSetting(),
			db.QuoteSimpleColumnName(idColumn), strings.Join(names, ", "), len(ids),
		))
	}

	return strings.Join(conditions, " AND "), nil
}

func idsByParent(refs []recordReference) map[string]map[string]struct{} {
	result := map[string]map[string]struct{}{}
	for _, r := range refs {
		if result[r.parentColl] == nil {
			result[r.parentColl] = map[string]struct{}{}
		}
		result[r.parentColl][r.parentId] = struct{}{}
	}
	return result
}
