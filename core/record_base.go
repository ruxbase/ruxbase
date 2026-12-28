package core

// ruxbase: the base of a record instance and the saves of request records.
//
// The base are the values that the instance knows to be stored: the loaded
// ones, replaced by the ones that it stored itself (once committed, or for the
// same transaction) and by the ones that it loaded after a commit. A save omits
// the columns that have their base value, so that it can't undo the changes of
// others.
//
// It applies to all columns of a request record (see isRequestRecord) and to
// the identity columns of every auth record that isn't guarded by a login.

import (
	"maps"
	"slices"
	"sync/atomic"

	"ganigeorgiev.com/pocketbase/dbx"
	"github.com/spf13/cast"
)

type recordBase struct {
	committed map[string]baseValue // replaced on change, never modified
	applied   map[*patchOpID]bool  // the stored modifier operations, as committed
	writes    []*baseWrite         // the newer writes, the latest is the last
}

// baseValue is a stored value in the form of the instance that wrote it and in
// the one of the database. They differ eg. in the order of the keys of a json.
type baseValue struct {
	sent, stored any // raw values
}

// baseWrite is what a write has stored. It is shared with the copies that are
// taken while it isn't completed.
type baseWrite struct {
	tx     *dbx.Tx
	values map[string]baseValue
	ops    []*patchOpID
	state  atomic.Int32
	// set unless the outcome of the commit is unknown
	rolledBack atomic.Bool
}

const (
	writeOpen int32 = iota
	writeCommitted
	writeDropped
)

// visible reports whether app sees the values of the write.
func (w *baseWrite) visible(tx *dbx.Tx) bool {
	state := w.state.Load()
	return state == writeCommitted || (state == writeOpen && w.tx == tx)
}

// isRequestRecord reports whether the record was loaded for a request (armed or
// guarded by a login) and is still the same row. So are all its copies.
func (m *Record) isRequestRecord() bool {
	if m.IsNew() {
		return false
	}
	if m.arm != nil {
		return m.isArmRow()
	}

	return m.changedIdentity != nil && cast.ToString(m.LastSavedPK()) == cast.ToString(m.originalData[idColumn])
}

// tracks reports whether a save of the record omits the column if it has its
// base value. The identity columns of a guarded record have their own rules.
func (m *Record) tracks(column string) bool {
	if column == idColumn {
		return false
	}
	if slices.Contains(loginIdentityFields, column) && m.collection.IsAuth() {
		return m.changedIdentity == nil
	}

	return m.isRequestRecord() && m.collection.Fields.GetByName(column) != nil
}

// baseOf returns the base of the column for a write of app.
func (m *Record) baseOf(app App, column string) (baseValue, bool) {
	if m.base == nil {
		return m.loadedValue(column), false
	}
	tx := appTx(app)
	for _, w := range slices.Backward(m.base.writes) {
		if value, ok := w.values[column]; ok && w.visible(tx) {
			return value, true
		}
	}
	if value, ok := m.base.committed[column]; ok {
		return value, true
	}

	return m.loadedValue(column), false
}

func (m *Record) loadedValue(column string) baseValue {
	return baseValue{m.originalData[column], m.originalData[column]}
}

// driverForm returns the database form of a raw value of the column.
func (m *Record) driverForm(column string, raw any) (any, error) {
	if _, ok := raw.(*PasswordFieldValue); ok {
		return identityValue(raw), nil
	}
	field := m.collection.Fields.GetByName(column)
	if field == nil {
		return raw, nil
	}
	if _, ok := field.(*PasswordField); ok {
		if hash, ok := raw.(string); ok {
			return hash, nil // the identity columns keep the hash
		}
	}

	return driverValueOf(m.collection, field, raw)
}

// chosenByModel reports whether value, which a model exports for the column, isn't
// the one of its record (see [DBExporter]). Such a value is written as it is.
func (m *Record) chosenByModel(column string, value any) bool {
	own, err := m.driverForm(column, m.GetRaw(column))
	return err != nil || !areValuesEqual(value, own)
}

// equalsBase reports whether value, which is written by app, is the one that the
// row has, as far as the instance knows.
func (m *Record) equalsBase(app App, column string, value any) bool {
	base, _ := m.baseOf(app, column)
	for _, raw := range []any{base.stored, base.sent} {
		if form, err := m.driverForm(column, raw); err == nil && areValuesEqual(value, form) {
			return true
		}
	}

	return false
}

// omitBaseValues removes from data the columns that have their base value,
// except the ones with modifiers that the record hasn't stored yet.
func (m *Record) omitBaseValues(app App, data map[string]any) {
	pending := m.pendingModifiers(app)
	for name, value := range data {
		if _, ok := pending[name]; ok || !m.tracks(name) {
			continue
		}
		if !m.chosenByModel(name, value) && m.equalsBase(app, name, value) {
			delete(data, name)
		}
	}
}

// ownValues returns the tracked values of data that the record holds, without
// the ones that only its model chose.
func (m *Record) ownValues(data map[string]any) map[string]any {
	values := map[string]any{}
	for name, value := range data {
		if m.tracks(name) && !m.chosenByModel(name, value) {
			values[name] = value
		}
	}

	return values
}

// allOps returns the operations of the modifiers.
func allOps(modifiers map[string]fieldModifier) []*patchOpID {
	var result []*patchOpID
	for _, modifier := range modifiers {
		result = append(result, modifier.ids...)
	}

	return result
}

// sharesModifiers reports whether a save of the record has to check which of its
// modifier operations another copy has stored.
func (m *Record) sharesModifiers(app App) bool {
	return m.arm != nil && m.arm.shared.Load() && m.isArmRow() && len(m.pendingModifiers(app)) > 0
}

// holdModifiers gives a record without an armed write the state that its
// modifiers need.
func (m *Record) holdModifiers() {
	if m.arm == nil {
		m.arm = &recordArm{row: m.rowKey()}
		m.arm.spent.Store(true)
	}
}

// pendingModifiers returns the modifiers of the record without the operations
// that it has stored itself (nil fields without others).
func (m *Record) pendingModifiers(app App) map[string]fieldModifier {
	if len(m.modifiers) == 0 {
		return nil
	}

	applied := m.ownOps(app)
	result := map[string]fieldModifier{}
	for name, modifier := range m.modifiers {
		ops, ids := modifier.pending(applied)
		if len(ops) > 0 {
			result[name] = fieldModifier{ops: ops, ids: ids, base: modifier.base}
		}
	}

	return result
}

// ownOps returns the modifier operations that the writes of the instance have
// stored, as seen by app.
func (m *Record) ownOps(app App) map[*patchOpID]bool {
	if m.base == nil {
		return nil
	}
	result := maps.Clone(m.base.applied)
	if result == nil {
		result = map[*patchOpID]bool{}
	}
	tx := appTx(app)
	for _, w := range m.base.writes {
		if w.visible(tx) {
			for _, op := range w.ops {
				result[op] = true
			}
		}
	}

	return result
}

// addBase remembers a write of app, until a rollback of its transaction.
func (m *Record) addBase(app App, values map[string]baseValue, ops []*patchOpID) {
	if len(values) == 0 && len(ops) == 0 {
		return
	}
	if m.base == nil {
		m.base = &recordBase{}
	}
	m.base.fold()

	w := &baseWrite{tx: appTx(app), values: values, ops: ops}
	m.base.writes = append(m.base.writes, w)

	info := mainTxInfo(app)
	if info == nil {
		w.state.Store(writeCommitted)
		return
	}
	info.onSettle(func(txErr error) {
		// the outcome of a commit with an unknown result isn't taken as stored
		if txErr == nil {
			w.state.Store(writeCommitted)
			return
		}
		if !isUnknownCommitError(txErr) {
			w.rolledBack.Store(true)
		}
		w.state.Store(writeDropped)
	})
}

// addCommittedBase remembers values that are known to be committed.
func (m *Record) addCommittedBase(values map[string]baseValue) {
	if len(values) == 0 {
		return
	}
	if m.base == nil {
		m.base = &recordBase{}
	}
	m.base.fold()

	w := &baseWrite{values: values}
	w.state.Store(writeCommitted)
	m.base.writes = append(m.base.writes, w)
}

// latestValue is the value of the newest write that isn't rolled back.
func (m *Record) latestValue(column string) any {
	if m.base != nil {
		for _, w := range slices.Backward(m.base.writes) {
			if value, ok := w.values[column]; ok && w.state.Load() != writeDropped {
				return value.sent
			}
		}
		if value, ok := m.base.committed[column]; ok {
			return value.sent
		}
	}

	return m.originalData[column]
}

// hasBaseValue reports whether the value of the column wasn't changed since it
// was loaded or stored.
func (m *Record) hasBaseValue(column string) bool {
	field := m.collection.Fields.GetByName(column)
	return field != nil && sameValue(field, m.GetRaw(column), m.latestValue(column))
}

// fold merges the completed writes that precede the open ones.
func (b *recordBase) fold() {
	n := 0
	for ; n < len(b.writes) && b.writes[n].state.Load() != writeOpen; n++ {
		w := b.writes[n]
		if w.state.Load() == writeDropped {
			continue
		}
		committed := map[string]baseValue{}
		maps.Copy(committed, b.committed)
		maps.Copy(committed, w.values)
		applied := map[*patchOpID]bool{}
		maps.Copy(applied, b.applied)
		for _, op := range w.ops {
			applied[op] = true
		}
		b.committed, b.applied = committed, applied
	}
	b.writes = slices.Delete(b.writes, 0, n)
}

// copyBase gives the record its own copy of the base of the source.
func (m *Record) copyBase(source *Record) {
	if b := source.base; b != nil {
		m.base = &recordBase{b.committed, b.applied, slices.Clone(b.writes)}
	}
}

// noteStored remembers the values of data, which app has written to the row,
// and the modifier operations. row is the written row, if it is known.
func (m *Record) noteStored(app App, data map[string]any, row *Record, ops []*patchOpID) {
	values := map[string]baseValue{}
	for name, value := range m.ownValues(data) {
		sent := copyFieldValue(m.GetRaw(name))
		if slices.Contains(loginIdentityFields, name) && m.collection.IsAuth() {
			sent = value
		}
		stored := sent
		if row != nil {
			stored = row.GetRaw(name)
		}
		values[name] = baseValue{sent, stored}
	}
	m.addBase(app, values, ops)
}
