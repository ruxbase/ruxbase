package core

// ruxbase: a transaction can't commit a relation to a record that is deleted
//
// The new references are collected while the transaction runs and are checked
// right before its commit: each related record is locked with FOR KEY SHARE SKIP
// LOCKED, so a write never holds such a lock while it waits for another one. A
// record that is locked by a delete is polled for a short time. If it stays
// locked the write fails and not the delete.
//
// SKIP LOCKED can still wait: if the other transaction updated a record before
// it deleted it, PostgreSQL follows the newer version and waits there. The
// locking reads therefore run with a short lock_timeout (see referenceLockTimeout).

import (
	"errors"
	"sync"
	"time"

	"ganigeorgiev.com/pocketbase/dbx"
	"github.com/AbdullahZaher/ruxbase/tools/list"
)

const (
	// referenceWaitSingle is how long a write outside of a transaction polls a
	// locked related record (it holds no locks between the attempts).
	referenceWaitSingle = 3 * time.Second
	// referenceWaitTx is how long a transaction polls before its commit.
	referenceWaitTx = 1 * time.Second
	// referenceWaitBlocking is how long a transaction polls although another
	// session waits for it.
	referenceWaitBlocking = 100 * time.Millisecond

	// referenceLockTimeout bounds a wait of a locking read. It is below the
	// default deadlock_timeout so that the read gives up first.
	referenceLockTimeout = referenceWaitBlocking

	referencePollMin = 5 * time.Millisecond
	referencePollMax = 100 * time.Millisecond

	// referenceChunk is the max number of ids of a single check query.
	referenceChunk = 1000
)

// errReferenceNotLocked rolls back an attempt of a write outside of a transaction.
var errReferenceNotLocked = errors.New("a related record is locked or missing")

// recordReference is a relation value that a write added to a record. The
// collections and the field are ids because they can change before the commit.
type recordReference struct {
	collectionId string // the referencing record
	recordId     string
	fieldId      string
	fieldName    string
	parentId     string // the referenced record
	parentColl   string
}

// recordReferences are the unchecked references of a transaction.
type recordReferences struct {
	mu    sync.Mutex
	items []recordReference
}

func (r *recordReferences) add(items []recordReference) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.items = append(r.items, items...)
}

func (r *recordReferences) take() []recordReference {
	r.mu.Lock()
	defer r.mu.Unlock()
	items := r.items
	r.items = nil
	return items
}

// addReferences leaves the references to the commit check of the current
// transaction (false if the app isn't in a transaction of the main database).
func (app *BaseApp) addReferences(items []recordReference) bool {
	if app.mainTx == nil {
		return false
	}
	app.mainTx.references.add(items)
	return true
}

// validatedRecord returns the record of a model whose relations have to exist
// after the write (nil for the writes without validations).
func validatedRecord(model Model, withValidations bool, isForAuxDB bool) *Record {
	if !withValidations || isForAuxDB {
		return nil
	}
	if _, ok := model.(DBExporter); !ok {
		return nil
	}
	if event, ok := newRecordEventFromModelEvent(&ModelEvent{Model: model}); ok {
		return event.Record
	}
	return nil
}

// references returns the relation values of the written data columns.
// With only, the fields for which it returns false are skipped.
func (m *Record) references(data map[string]any, only func(f *RelationField) bool) []recordReference {
	var result []recordReference
	for _, field := range m.collection.Fields {
		f, ok := field.(*RelationField)
		if !ok {
			continue
		}
		if _, ok := data[f.Name]; !ok || (only != nil && !only(f)) {
			continue
		}
		for _, id := range list.ToUniqueStringSlice(m.GetRaw(f.Name)) {
			result = append(result, recordReference{
				collectionId: m.collection.Id,
				recordId:     m.Id,
				fieldId:      f.Id,
				fieldName:    f.Name,
				parentId:     id,
				parentColl:   f.CollectionId,
			})
		}
	}
	return result
}

// insertRecordRow inserts the data columns of a new validated record.
func (app *BaseApp) insertRecordRow(writeApp App, table string, record *Record, data map[string]any) error {
	_, err := app.writeWithReferences(writeApp, table, record.references(data, nil), func(db dbx.Builder) *dbx.Query {
		return db.Insert(table, data)
	})
	return err
}

// writeWithReferences executes the write of table and makes sure that the
// references exist when it is committed. It returns the number of written rows.
func (app *BaseApp) writeWithReferences(
	writeApp App,
	table string,
	refs []recordReference,
	statement func(db dbx.Builder) *dbx.Query,
) (int64, error) {
	if len(refs) == 0 {
		return executeAffected(statement(writeApp.NonconcurrentDB()))
	}

	if _, ok := writeApp.NonconcurrentDB().Unwrap().(*dbx.Tx); ok {
		return writeInTransaction(writeApp, refs, statement(writeApp.NonconcurrentDB()))
	}

	if _, ok := app.singleStatementOff.Load(table); !ok {
		affected, err := executeWithReferences(writeApp, table, refs, statement(writeApp.NonconcurrentDB()))
		switch {
		case isMarkerError(err, customTriggerMarker):
			app.singleStatementOff.Store(table, true)
		// a lock timeout of the write itself fails again in the retry
		case !isMarkerError(err, referenceLockedMarker) && sqlState(err) != lockNotAvailableState:
			return affected, err
		}
	}

	return app.writeRetrying(writeApp, refs, statement)
}

func executeAffected(query *dbx.Query) (int64, error) {
	result, err := query.Execute()
	if err != nil {
		return 0, err
	}
	return result.RowsAffected()
}

func writeInTransaction(writeApp App, refs []recordReference, write *dbx.Query) (int64, error) {
	affected, err := executeAffected(write)
	if err != nil {
		return 0, err
	}
	holder, ok := writeApp.(interface{ addReferences([]recordReference) bool })
	if !ok || !holder.addReferences(refs) {
		return 0, errors.New("missing transaction state")
	}
	return affected, nil
}

// writeRetrying writes in short transactions until all related records can be
// locked. Nothing is held and no hooks run between the attempts.
func (app *BaseApp) writeRetrying(
	writeApp App,
	refs []recordReference,
	statement func(db dbx.Builder) *dbx.Query,
) (int64, error) {
	var affected int64

	err := app.retryUntilLocked(writeApp, func(txApp App) ([]recordReference, error) {
		var err error
		if affected, err = executeAffected(statement(txApp.NonconcurrentDB())); err != nil || affected == 0 {
			return nil, err
		}
		return refs, nil
	})
	if err != nil {
		return 0, err
	}
	return affected, nil
}

// retryUntilLocked runs write in a new transaction until the references that it
// returns can be locked.
func (app *BaseApp) retryUntilLocked(writeApp App, write func(txApp App) ([]recordReference, error)) error {
	deadline := time.Now().Add(referenceWaitSingle)

	for wait := referencePollMin; ; wait = min(wait*2, referencePollMax) {
		var locked, missing []recordReference

		err := writeApp.RunInTransaction(func(txApp App) error {
			refs, err := write(txApp)
			if err != nil || len(refs) == 0 {
				return err
			}
			locked, missing, err = lockReferences(app.Context(), txApp, refs, app.config.QueryTimeout)
			if isLockTimeout(err) {
				locked, err = refs, errReferenceNotLocked
			}
			if err == nil && len(locked)+len(missing) > 0 {
				err = errReferenceNotLocked
			}
			return err
		})
		if !errors.Is(err, errReferenceNotLocked) {
			return err
		}
		if len(missing) > 0 {
			return missingReferencesError(missing)
		}
		if time.Now().After(deadline) {
			return missingReferencesError(locked)
		}
		if err := sleep(app.Context(), wait); err != nil {
			return err
		}
	}
}

// writeChecked runs a write of which the new references are known only after it,
// and makes sure that they exist when it is committed.
func (app *BaseApp) writeChecked(writeApp App, write func(App) ([]recordReference, error)) error {
	if _, ok := writeApp.NonconcurrentDB().Unwrap().(*dbx.Tx); !ok {
		return app.retryUntilLocked(writeApp, write)
	}

	return writeApp.RunInTransaction(func(txApp App) error {
		refs, err := write(txApp)
		if err != nil || len(refs) == 0 {
			return err
		}
		holder, ok := txApp.(interface{ addReferences([]recordReference) bool })
		if !ok || !holder.addReferences(refs) {
			return errors.New("missing transaction state")
		}
		return nil
	})
}
