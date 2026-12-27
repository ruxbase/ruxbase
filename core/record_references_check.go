package core

// ruxbase: the check of the references right before the commit

import (
	"context"
	"database/sql"
	"errors"
	"maps"
	"slices"
	"strconv"
	"time"

	"ganigeorgiev.com/pocketbase/dbx"
	validation "ganigeorgiev.com/pocketbase/ozzo-validation/v4"
	"github.com/AbdullahZaher/ruxbase/tools/list"
)

// checkReferences is called right before the commit of the transaction.
func (app *BaseApp) checkReferences(ctx context.Context) error {
	refs := app.mainTx.references.take()
	if len(refs) == 0 {
		return nil
	}

	// a scoped role may be unable to lock the related records
	return runWithSessionRole(app, func() error {
		return app.pollReferences(ctx, refs)
	})
}

func (app *BaseApp) pollReferences(ctx context.Context, refs []recordReference) error {
	start := time.Now()

	for wait := referencePollMin; ; wait = min(wait*2, referencePollMax) {
		locked, missing, err := lockReferences(ctx, app, refs, app.config.QueryTimeout)
		switch {
		case isLockTimeout(err):
			// the transaction can't continue
			return newMissingReferences(refs)
		case err != nil:
			return err
		case len(missing) > 0:
			return newMissingReferences(missing)
		case len(locked) == 0:
			return nil
		}

		waited := time.Since(start)
		if waited > referenceWaitTx {
			return newMissingReferences(locked)
		}
		if waited > referenceWaitBlocking {
			blocking, err := isBlockingOthers(ctx, app)
			if err != nil {
				return err
			}
			if blocking {
				return newMissingReferences(locked)
			}
		}

		refs = locked
		if err := sleep(ctx, wait); err != nil {
			return err
		}
	}
}

// missingReferences is the error of a commit that is rejected because of its
// relations. It unwraps to the usual validation errors.
type missingReferences struct {
	errs      error
	recordIds []string // the referencing records
}

func newMissingReferences(refs []recordReference) *missingReferences {
	return &missingReferences{errs: missingReferencesError(refs), recordIds: recordIds(refs)}
}

func (e *missingReferences) Error() string { return e.errs.Error() }

func (e *missingReferences) Unwrap() error { return e.errs }

// RejectedRecordIds returns the ids of the records with the rejected relations.
func (e *missingReferences) RejectedRecordIds() []string { return e.recordIds }

func recordIds(refs []recordReference) []string {
	ids := make([]string, len(refs))
	for i, r := range refs {
		ids[i] = r.recordId
	}
	return ids
}

func missingReferencesError(refs []recordReference) error {
	errs := validation.Errors{}
	for _, r := range refs {
		errs[r.fieldName] = validation.NewError("validation_missing_rel_records", "Failed to find all relation records with the provided ids")
	}
	return errs
}

func sleep(ctx context.Context, d time.Duration) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(d):
		return nil
	}
}

func isBlockingOthers(ctx context.Context, app App) (bool, error) {
	var blocking bool
	err := app.NonconcurrentDB().NewQuery(
		"SELECT EXISTS (SELECT 1 FROM pg_catalog.pg_locks WHERE NOT granted AND pg_catalog.pg_backend_pid() = ANY(pg_catalog.pg_blocking_pids(pid)))",
	).WithContext(ctx).Row(&blocking)
	return blocking, err
}

// lockReferences locks the related records without waiting. It returns the
// stored references to the records that another transaction has locked and the
// stored references to missing records.
func lockReferences(
	ctx context.Context,
	txApp App,
	refs []recordReference,
	timeout time.Duration,
) (locked []recordReference, missing []recordReference, err error) {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	unlocked := map[string]map[string]bool{} // parent collection -> id -> exists
	for collectionId, ids := range idsByParent(refs) {
		rest, err := lockRecords(ctx, txApp, collectionId, slices.Collect(maps.Keys(ids)))
		if err != nil {
			return nil, nil, err
		}
		if len(rest) > 0 {
			unlocked[collectionId] = rest
		}
	}
	if len(unlocked) == 0 {
		return nil, nil, nil
	}

	suspects := slices.DeleteFunc(slices.Clone(refs), func(r recordReference) bool {
		_, ok := unlocked[r.parentColl][r.parentId]
		return !ok
	})
	// the same transaction may have removed the reference again
	stored, err := storedReferences(ctx, txApp, suspects)
	if err != nil {
		return nil, nil, err
	}

	for _, r := range stored {
		if unlocked[r.parentColl][r.parentId] {
			locked = append(locked, r)
		} else {
			missing = append(missing, r)
		}
	}
	return locked, missing, nil
}

// lockRecords locks the records of the collection and returns the ids that
// couldn't be locked, with whether the record still exists.
func lockRecords(ctx context.Context, txApp App, collectionId string, ids []string) (map[string]bool, error) {
	collection, err := txApp.FindCachedCollectionByNameOrId(collectionId)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil // deleted later in the transaction
	}
	if err != nil {
		return nil, err
	}

	db := txApp.NonconcurrentDB()
	rest := map[string]bool{}
	for _, id := range ids {
		rest[id] = false
	}

	selectIds := func(ids []string, lock string) ([]string, error) {
		query := db.Select(idColumn).From(collection.Name).
			AndWhere(dbx.In(idColumn, list.ToInterfaceSlice(ids)...))
		if lock != "" {
			query.PostFragment(lock)
		}
		return columnRows(query.WithContext(ctx).Build())
	}

	err = withReferenceLockTimeout(ctx, db, func() error {
		for chunk := range slices.Chunk(ids, referenceChunk) {
			found, err := selectIds(chunk, "FOR KEY SHARE SKIP LOCKED")
			if err != nil {
				return err
			}
			for _, id := range found {
				delete(rest, id)
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}

	for chunk := range slices.Chunk(slices.Collect(maps.Keys(rest)), referenceChunk) {
		visible, err := selectIds(chunk, "")
		if err != nil {
			return nil, err
		}
		for _, id := range visible {
			rest[id] = true
		}
	}

	return rest, nil
}

const lockNotAvailableState = "55P03"

// lockTimeoutError marks the lock timeout of a locking read, so that it can't be
// confused with one of a write.
type lockTimeoutError struct{ err error }

func (e lockTimeoutError) Error() string { return e.err.Error() }

func isLockTimeout(err error) bool {
	var timeout lockTimeoutError
	return errors.As(err, &timeout)
}

// withReferenceLockTimeout runs the locking reads of fn with referenceLockTimeout
// and then restores the lock_timeout of the transaction, which its commit and
// deferred triggers run with. After a timeout the transaction is aborted.
func withReferenceLockTimeout(ctx context.Context, db dbx.Builder, fn func() error) error {
	var previous string
	err := db.NewQuery("SELECT current_setting('lock_timeout')").WithContext(ctx).Row(&previous)
	if err != nil {
		return err
	}

	set := func(value string) error {
		_, err := db.NewQuery("SELECT set_config('lock_timeout', {:value}, true)").
			Bind(dbx.Params{"value": value}).WithContext(ctx).Execute()
		return err
	}
	if err := set(referenceLockTimeoutSetting()); err != nil {
		return err
	}

	if err := fn(); err != nil {
		if sqlState(err) == lockNotAvailableState {
			return lockTimeoutError{err}
		}
		return err
	}

	return set(previous)
}

func referenceLockTimeoutSetting() string {
	return strconv.FormatInt(referenceLockTimeout.Milliseconds(), 10) + "ms"
}

// storedReferences returns the references that the referencing records still have.
func storedReferences(ctx context.Context, txApp App, refs []recordReference) ([]recordReference, error) {
	type target struct{ collectionId, fieldId, parentId string }

	byTarget := map[target][]recordReference{}
	for _, r := range refs {
		key := target{r.collectionId, r.fieldId, r.parentId}
		byTarget[key] = append(byTarget[key], r)
	}

	var result []recordReference
	for key, group := range byTarget {
		collection, err := txApp.FindCachedCollectionByNameOrId(key.collectionId)
		if errors.Is(err, sql.ErrNoRows) {
			continue
		}
		if err != nil {
			return nil, err
		}
		field, ok := collection.Fields.GetById(key.fieldId).(*RelationField)
		if !ok {
			continue // removed later in the transaction
		}

		found, err := recordsWithValue(ctx, txApp.NonconcurrentDB(), collection.Name, field, key.parentId, recordIds(group))
		if err != nil {
			return nil, err
		}
		for _, r := range group {
			if slices.Contains(found, r.recordId) {
				r.fieldName = field.Name
				result = append(result, r)
			}
		}
	}
	return result, nil
}

// recordsWithValue returns which of the ids have parentId in the relation field.
func recordsWithValue(ctx context.Context, db dbx.Builder, table string, field *RelationField, parentId string, ids []string) ([]string, error) {
	column := db.QuoteSimpleColumnName(field.Name)
	condition := column + "={:parent}"
	if field.IsMultiple() {
		condition = "jsonb_exists(" + column + ", {:parent})"
	}

	var result []string
	for chunk := range slices.Chunk(ids, referenceChunk) {
		found, err := columnRows(db.Select(idColumn).From(table).
			Where(dbx.In(idColumn, list.ToInterfaceSlice(chunk)...)).
			AndWhere(dbx.NewExp(condition, dbx.Params{"parent": parentId})).
			WithContext(ctx).Build())
		if err != nil {
			return nil, err
		}
		result = append(result, found...)
	}
	return result, nil
}

// columnRows returns the first column (dbx drops the errors reported after the first row).
func columnRows(query *dbx.Query) ([]string, error) {
	rows, err := query.Rows()
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	var result []string
	for rows.Next() {
		var v string
		if err := rows.Scan(&v); err != nil {
			return nil, err
		}
		result = append(result, v)
	}
	return result, rows.Err()
}
