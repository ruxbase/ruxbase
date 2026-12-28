package core

// ruxbase: the modifiers of an armed record and its copies are stored once.
//
// A record and its copies share the modifier operations that they had when they
// were copied. Every first save of such a record, armed or not, locks the row
// and applies to the stored value only the operations that no committed write
// (or one of the same transaction) has stored.

import (
	"database/sql"
	"errors"
	"fmt"
	"maps"
	"slices"
	"sync/atomic"

	"ganigeorgiev.com/pocketbase/dbx"
	"github.com/spf13/cast"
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
	if m.arm == nil || !m.arm.shared.Load() || m.arm.disarmed.Load() || len(m.modifiers) == 0 || !m.isArmRow() {
		return false
	}

	return !m.saved || !m.arm.spent.Load() || (m.undone != nil && m.undone.Load())
}

// rowKey identifies the row that a save of the record writes.
func (m *Record) rowKey() string {
	return m.collection.Id + "/" + cast.ToString(m.LastSavedPK())
}

// isArmRow reports whether the record is still the row for which it was armed
// (eg. not a copy that is saved as a new record).
func (m *Record) isArmRow() bool {
	return !m.IsNew() && m.arm.row == m.rowKey()
}

// detachedArm is the armed state that a record had before it was saved as
// another row.
type detachedArm struct {
	arm       *recordArm
	modifiers map[string]fieldModifier
}

// detachArm makes the record independent of the copies with which it shares the
// armed write. It is called after the record was inserted or saved as another
// row, so that its later saves are plain ones. A rollback restores it, unless
// the record was loaded again.
func (m *Record) detachArm(app App) {
	if m.arm == nil {
		return
	}

	detached := &detachedArm{arm: m.arm, modifiers: m.modifiers}
	m.arm, m.modifiers, m.detached = nil, nil, detached

	if !app.IsTransactional() {
		return
	}
	app.TxInfo().OnComplete(func(txErr error) error {
		if txErr != nil && m.detached == detached {
			m.arm, m.modifiers, m.detached = detached.arm, detached.modifiers, nil
		}
		return nil
	})
}

// appliesBound reports whether ops has a modifier of the request.
//
// A shared write without one applies only the modifiers of hooks: the request
// was authorized by the write that stored its own ones, and the row can be in a
// state that only that write led to, so the rules aren't checked again.
func (a *recordArm) appliesBound(ops []*patchOpID) bool {
	return slices.ContainsFunc(ops, func(op *patchOpID) bool { return a.bound[op] })
}

// opRow is a modifier operation stored in a row.
type opRow struct {
	op  *patchOpID
	row string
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

// opWriter is the transaction that stored a modifier operation: the top level
// one and the savepoint of it that wrote the row (the same without a savepoint).
type opWriter struct{ top, sub string }

// appliedOps returns the operations of the record that are stored. txApp must
// hold the row lock.
//
// An operation is stored if the savepoint that wrote it is committed, or if it
// is in progress in the current transaction. The writers of other transactions
// held the row lock until their end or until they rolled their savepoint back.
func (m *Record) appliedOps(txApp App) (map[*patchOpID]bool, error) {
	db := txApp.NonconcurrentDB()

	var current string
	if err := db.NewQuery("SELECT pg_current_xact_id()::text").Row(&current); err != nil {
		return nil, err
	}

	row := m.rowKey()

	m.arm.mu.Lock()
	registered := maps.Clone(m.arm.applied)
	m.arm.mu.Unlock()

	stored := map[opWriter]bool{}
	result := map[*patchOpID]bool{}

	for _, modifier := range m.modifiers {
		for _, id := range modifier.ids {
			writer, ok := registered[opRow{id, row}]
			if !ok {
				continue
			}
			done, checked := stored[writer]
			if !checked {
				var status string
				err := db.NewQuery("SELECT coalesce(pg_xact_status({:xid}::text::xid8), 'unknown')").
					Bind(dbx.Params{"xid": writer.sub}).
					Row(&status)
				if err != nil {
					return nil, err
				}
				switch {
				case status == "committed", status == "in progress" && writer.top == current:
					done = true
				case status != "aborted":
					return nil, fmt.Errorf("unexpected status %q of the transaction that wrote the record", status)
				}
				stored[writer] = done
			}
			result[id] = done
		}
	}

	return result, nil
}

// registerOps remembers that the current transaction wrote the operations to the
// row. It must be called after the write and before the commit.
//
// The savepoint that wrote is read from xmin of the row, which has only the low
// 32 bits of its id: they are added to the top level id (a savepoint is never
// older). A row without a version of the current transaction (eg. deleted)
// registers nothing. It must not be called for a write that didn't change the
// row, eg. one suppressed by a trigger.
func (m *Record) registerOps(txApp App, table string, id any, ops []*patchOpID) error {
	if len(ops) == 0 {
		return nil
	}

	var writer opWriter
	var status string
	err := runWithSessionRole(txApp, func() error {
		return txApp.NonconcurrentDB().NewQuery(
			// the status of a future id is an error, hence the CASE. Only the
			// innermost query reads the table, with qualified columns, so that
			// no name of its collection or fields can collide.
			"SELECT [[top]]::text, ([[top]] + [[distance]])::text, CASE WHEN [[distance]] < 2147483648"+
				" THEN coalesce(pg_xact_status(([[top]] + [[distance]])::text::xid8), 'unknown') ELSE 'unknown' END"+
				" FROM (SELECT [[top]], mod([[low]] - mod([[top]], 4294967296) + 4294967296, 4294967296) AS [[distance]]"+
				" FROM (SELECT [[r]].xmin::text::bigint AS [[low]], pg_current_xact_id()::text::bigint AS [[top]]"+
				" FROM {{"+table+"}} AS [[r]] WHERE [[r."+idColumn+"]] = {:id}) AS [[v]]) AS [[w]]").
			Bind(dbx.Params{"id": id}).
			Row(&writer.top, &writer.sub, &status)
	})
	if errors.Is(err, sql.ErrNoRows) || (err == nil && status != "in progress") {
		return nil
	}
	if err != nil {
		return err
	}

	m.arm.mu.Lock()
	defer m.arm.mu.Unlock()

	if m.arm.applied == nil {
		m.arm.applied = map[opRow]opWriter{}
	}
	for _, op := range ops {
		if op != nil {
			m.arm.applied[opRow{op, m.rowKey()}] = writer
		}
	}

	return nil
}

// replaySharedOps locks the row and replaces in data of a plain write the values
// of the modified columns. The returned func must be called, in the same
// transaction, after the write succeeded, with the number of written rows.
//
// A scoped role reads only the modified columns and, as for its other writes,
// the rules aren't checked again.
func (app *BaseApp) replaySharedOps(txApp App, model Model, record *Record, data map[string]any, validate bool) (func(written int64) error, error) {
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

	applied, err := record.appliedOps(txApp)
	if err != nil {
		return nil, err
	}

	w := &armedWrite{app: app, model: model, record: record, validate: validate, writeApp: txApp, plain: true}
	target, _, derived, ops, err := w.replay(txApp, row, data, applied)
	if err != nil {
		return nil, err
	}

	if check := record.arm.check; check != nil && !scoped && record.arm.appliesBound(ops) {
		if err := check(txApp, row, target); err != nil {
			return nil, err
		}
	}

	for _, name := range modified {
		if _, written := data[name]; !written && record.collection.Fields.GetByName(name) != nil {
			derived[name] = row.GetRaw(name)
		}
	}

	return func(written int64) error {
		if written == 0 { // eg. suppressed by a trigger
			return nil
		}
		if err := record.registerOps(txApp, model.TableName(), model.LastSavedPK(), ops); err != nil {
			return err
		}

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
		return nil
	}, nil
}
