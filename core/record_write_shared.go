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
	"strings"
	"sync/atomic"

	"ganigeorgiev.com/pocketbase/dbx"
	"github.com/spf13/cast"
)

// patchOpID identifies one modifier operation or one change of a column (not of
// size 0, so that every allocation is distinct).
type patchOpID struct {
	unknown atomic.Bool // of a write that stores it, see record_modifier_unknown.go
}

// shareModifiers is called when the record is copied to clone.
func (m *Record) shareModifiers(clone *Record) {
	if m.arm != nil && len(m.modifiers) > 0 {
		m.arm.shared.Store(true)
	}
}

// rowKey identifies the row that a save of the record writes.
func (m *Record) rowKey() string {
	return m.collection.Id + "/" + cast.ToString(m.LastSavedPK())
}

// isArmRow reports whether the record is still the row for which it was armed
// (eg. not a copy that is saved as a new record).
func (m *Record) isArmRow() bool {
	if m.IsNew() {
		return false
	}
	// as rowKey, without building it: this is asked for every column
	row, ok := strings.CutPrefix(m.arm.row, m.collection.Id)
	row, separated := strings.CutPrefix(row, "/")
	return ok && separated && row == m.lastSavedPK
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

	info := mainTxInfo(app)
	if info == nil {
		return
	}
	info.onSettle(func(txErr error) {
		if txErr != nil && m.detached == detached {
			m.arm, m.modifiers, m.detached = detached.arm, detached.modifiers, nil
		}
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

// writerStatus reports which writes the current transaction sees. It must hold
// the lock of the row that they wrote.
type writerStatus struct {
	db      dbx.Builder
	current string
	known   map[opWriter]bool
}

// stored reports whether the savepoint that wrote is committed, or is in
// progress in the current transaction. The writers of other transactions held
// the row lock until their end or until they rolled their savepoint back.
func (w *writerStatus) stored(writer opWriter) (bool, error) {
	if done, ok := w.known[writer]; ok {
		return done, nil
	}
	if w.current == "" {
		if err := w.db.NewQuery("SELECT pg_current_xact_id()::text").Row(&w.current); err != nil {
			return false, err
		}
		w.known = map[opWriter]bool{}
	}

	var status string
	err := w.db.NewQuery("SELECT coalesce(pg_xact_status({:xid}::text::xid8), 'unknown')").
		Bind(dbx.Params{"xid": writer.sub}).
		Row(&status)
	if err != nil {
		return false, err
	}

	done := status == "committed" || (status == "in progress" && writer.top == w.current)
	if !done && status != "aborted" {
		return false, fmt.Errorf("unexpected status %q of the transaction that wrote the record", status)
	}
	w.known[writer] = done

	return done, nil
}

// appliedOps returns the operations of the record that are stored. txApp must
// hold the row lock.
func (m *Record) appliedOps(txApp App) (map[*patchOpID]bool, error) {
	writers := &writerStatus{db: txApp.NonconcurrentDB()}
	row := m.rowKey()

	m.arm.mu.Lock()
	registered := maps.Clone(m.arm.applied)
	m.arm.mu.Unlock()

	result := map[*patchOpID]bool{}

	for _, modifier := range m.modifiers {
		for _, id := range modifier.ids {
			writer, ok := registered[opRow{id, row}]
			if !ok {
				continue
			}
			done, err := writers.stored(writer)
			if err != nil {
				return nil, err
			}
			result[id] = done
		}
	}

	return result, nil
}

// writerOfRow returns the transaction and savepoint that wrote the row version,
// or false without one of the current transaction (eg. a deleted row).
//
// The savepoint is read from xmin of the row, which has only the low 32 bits of
// its id: they are added to the top level id (a savepoint is never older).
func writerOfRow(txApp App, table string, id any) (opWriter, bool, error) {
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
		return opWriter{}, false, nil
	}
	if err != nil {
		return opWriter{}, false, err
	}

	return writer, true, nil
}

// registerOps remembers that writer wrote the operations to the row. It must be
// called after the write and before the commit, and not for a write that didn't
// change the row, eg. one suppressed by a trigger.
func (m *Record) registerOps(writer opWriter, ops []*patchOpID) {
	m.arm.register(ops, m.rowKey(), writer)
}

func (a *recordArm) register(ops []*patchOpID, row string, writer opWriter) {
	if len(ops) == 0 || writer.sub == "" {
		return
	}

	a.mu.Lock()
	defer a.mu.Unlock()

	if a.applied == nil {
		a.applied = map[opRow]opWriter{}
	}
	for _, op := range ops {
		if op != nil {
			a.applied[opRow{op, row}] = writer
		}
	}
}

// lockSharedRow locks the row and returns the columns that replaySharedOps reads,
// together with the set of selected column names, or nil if there is no row.
func lockSharedRow(txApp App, model Model, record *Record, data map[string]any) (*Record, map[string]bool, error) {
	read := map[string]bool{}
	for name := range record.modifiers {
		read[name] = true
	}
	if record.sharedSet() != nil {
		for name := range data {
			if record.tracks(name) && record.changeableField(name) != nil {
				read[name] = true
			}
		}
	}

	row, err := scanRecord(record.collection, txApp.NonconcurrentDB().
		Select(append([]string{idColumn}, slices.Sorted(maps.Keys(read))...)...).
		From(model.TableName()).
		AndWhere(dbx.HashExp{idColumn: model.LastSavedPK()}).
		PostFragment("FOR NO KEY UPDATE").
		Build())
	return row, read, err
}

// replaySharedOps locks the row for a plain write of a scoped role, leaves out
// the changes that another copy has stored and replaces in data the values of
// the modified columns. The returned func must be called, in the same
// transaction, after the write succeeded, with the number of written rows.
//
// A scoped role reads only those columns and, as for its other writes, the
// rules aren't checked again.
func (app *BaseApp) replaySharedOps(txApp App, model Model, record *Record, plain *recordWrite, validate bool) (func(App, int64) error, error) {
	data := plain.columns
	row, read, err := lockSharedRow(txApp, model, record, data)
	if err != nil || row == nil {
		return nil, err // without a row the write has nothing to do
	}
	stored := func(column string) (any, bool) {
		if !read[column] {
			return nil, false
		}
		return row.GetRaw(column), true
	}
	others, err := record.copyStores(txApp, stored)
	if err != nil {
		return nil, err
	}
	plain.changes = record.omitBaseValues(txApp, data, others)

	w := &requestSave{app: app, model: model, record: record, validate: validate, writeApp: txApp, plain: true}
	w.shared, w.others = record.sharesModifiers(), others
	applied, err := w.appliedOps(txApp)
	if err != nil {
		return nil, err
	}
	_, _, derived, ops, err := w.replay(txApp, row, data, applied)
	if err != nil {
		return nil, err
	}
	if err := record.refuseUnknown(ops); err != nil {
		return nil, err
	}

	// a column that another copy has stored shows the stored value
	for name := range record.pendingModifiers(txApp, others) {
		if _, written := data[name]; !written && record.collection.Fields.GetByName(name) != nil {
			derived[name] = row.GetRaw(name)
		}
	}

	plain.ops = record.takenOps(txApp, ops, others)

	return func(holder App, written int64) error {
		if written == 0 { // eg. suppressed by a trigger
			return nil
		}
		// the savepoint of the statement has ended, holder decides the outcome
		w.writeApp = holder
		return w.settlePlain(plain, derived, ops)
	}, nil
}

// settlePlain registers the plain write of the locked row and shows the derived
// values in the record.
func (w *requestSave) settlePlain(plain *recordWrite, derived map[string]any, ops []*patchOpID) error {
	txApp, record, table, id := w.writeApp, w.record, w.model.TableName(), w.model.LastSavedPK()
	if err := record.markSharedWrite(txApp, table, id, plain); err != nil {
		return err
	}
	if w.shared {
		record.registerOps(plain.writer, ops)
	}

	if write := record.setStored(txApp, derived); write != nil {
		mainTxInfo(txApp).onSettle(func(txErr error) {
			if txErr != nil {
				write.rolledBack.Store(true)
			}
		})
	}

	return nil
}

// appliedOps returns the modifier operations that are stored already. txApp must
// hold the row lock.
func (w *requestSave) appliedOps(txApp App) (map[*patchOpID]bool, error) {
	applied := w.record.ownOps(txApp)
	// the operations that a plain value of a copy has taken over
	if w.others != nil && len(w.others.changes) > 0 {
		if applied == nil {
			applied = map[*patchOpID]bool{}
		}
		maps.Copy(applied, w.others.changes)
	}
	if !w.shared {
		return applied, nil
	}

	others, err := w.record.appliedOps(txApp)
	if err != nil {
		return nil, err
	}
	maps.Copy(others, applied)

	return others, nil
}
