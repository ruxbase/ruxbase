package core

// ruxbase: the modifiers of an armed record and its copies are stored once.
//
// A record and its copies share the modifier operations that they had when they
// were copied. Every first save of such a record, armed or not, locks the row
// and applies to the stored value only the operations that no committed write
// (or one of the same transaction) has stored.

import (
	"fmt"
	"maps"
	"slices"
	"sync/atomic"

	"ganigeorgiev.com/pocketbase/dbx"
)

// patchOpID identifies one modifier operation (not of size 0, so that every
// allocation is distinct).
type patchOpID struct{ _ byte }

// shareModifiers is called when the record is copied to clone.
func (m *Record) shareModifiers(clone *Record) {
	clone.undone = m.undone
	if m.arm != nil && len(m.modifiers) > 0 {
		m.arm.shared.Store(true)
	}
}

// writesSharedOps reports whether the save of the record has to check which of
// its operations are stored. The later saves of a record are plain ones.
func (m *Record) writesSharedOps() bool {
	if m.arm == nil || !m.arm.shared.Load() || m.arm.disarmed.Load() || len(m.modifiers) == 0 || m.IsNew() {
		return false
	}

	return !m.saved || !m.arm.spent.Load() || (m.undone != nil && m.undone.Load())
}

// pending returns the operations that aren't in applied, with their ids.
func (f fieldModifier) pending(applied map[*patchOpID]bool) ([]RecordPatchOp, []*patchOpID) {
	var ops []RecordPatchOp
	var ids []*patchOpID
	for i, op := range f.ops {
		var id *patchOpID
		if i < len(f.ids) {
			id = f.ids[i]
		}
		if !applied[id] {
			ops, ids = append(ops, op), append(ids, id)
		}
	}

	return ops, ids
}

// appliedOps returns the id of the transaction and the operations of the record
// that are stored. txApp must hold the row lock, which the writers of the
// operations held until their end, so none of them can be still in progress.
func (m *Record) appliedOps(txApp App) (string, map[*patchOpID]bool, error) {
	db := txApp.NonconcurrentDB()

	var xid string
	if err := db.NewQuery("SELECT pg_current_xact_id()::text").Row(&xid); err != nil {
		return "", nil, err
	}

	m.arm.mu.Lock()
	registered := maps.Clone(m.arm.applied)
	m.arm.mu.Unlock()

	committed := map[string]bool{xid: true}
	result := map[*patchOpID]bool{}

	for _, modifier := range m.modifiers {
		for _, id := range modifier.ids {
			writer, ok := registered[id]
			if !ok {
				continue
			}
			done, checked := committed[writer]
			if !checked {
				var status string
				err := db.NewQuery("SELECT coalesce(pg_xact_status({:xid}::text::xid8), 'unknown')").
					Bind(dbx.Params{"xid": writer}).
					Row(&status)
				if err != nil {
					return "", nil, err
				}
				if status != "committed" && status != "aborted" {
					return "", nil, fmt.Errorf("unexpected status %q of the transaction that wrote the record", status)
				}
				done = status == "committed"
				committed[writer] = done
			}
			result[id] = done
		}
	}

	return xid, result, nil
}

// register must be called before the commit of the transaction.
func (a *recordArm) register(ops []*patchOpID, xid string) {
	a.mu.Lock()
	defer a.mu.Unlock()

	if a.applied == nil {
		a.applied = map[*patchOpID]string{}
	}
	for _, id := range ops {
		if id != nil {
			a.applied[id] = xid
		}
	}
}

// replaySharedOps locks the row and replaces in data of a plain write the values
// of the modified columns. The returned func must be called, in the same
// transaction, after the write succeeded.
//
// A scoped role reads only the modified columns and, as for its other writes,
// the rules aren't checked again.
func (app *BaseApp) replaySharedOps(txApp App, model Model, record *Record, data map[string]any, validate bool) (func(), error) {
	modified := slices.Sorted(maps.Keys(record.modifiers))
	scoped := isRoleScoped(txApp)

	columns := []string{"*"}
	if scoped {
		columns = append([]string{idColumn}, modified...)
	}

	row, err := scanRecord(record.collection, txApp.NonconcurrentDB().
		Select(columns...).
		From(model.TableName()).
		AndWhere(dbx.HashExp{idColumn: model.LastSavedPK()}).
		PostFragment("FOR NO KEY UPDATE").
		Build())
	if err != nil || row == nil {
		return nil, err // without a row the write has nothing to do
	}

	xid, applied, err := record.appliedOps(txApp)
	if err != nil {
		return nil, err
	}

	w := &armedWrite{app: app, model: model, record: record, validate: validate, writeApp: txApp, plain: true}
	target, _, derived, ops, err := w.replay(txApp, row, data, applied)
	if err != nil {
		return nil, err
	}

	if check := record.arm.check; check != nil && !scoped {
		if err := check(txApp, row, target); err != nil {
			return nil, err
		}
	}

	for _, name := range modified {
		if _, written := data[name]; !written && record.collection.Fields.GetByName(name) != nil {
			derived[name] = row.GetRaw(name)
		}
	}

	return func() {
		record.arm.register(ops, xid)

		write := record.setStored(txApp, derived)
		undone := new(atomic.Bool)
		record.undone = undone
		txApp.TxInfo().OnComplete(func(txErr error) error {
			if txErr != nil {
				if write != nil {
					write.rolledBack.Store(true)
				}
				undone.Store(true)
			}
			return nil
		})
	}, nil
}
