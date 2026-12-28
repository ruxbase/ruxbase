package core

// ruxbase: a modifier is relative only to a value that is stored.
//
// A modifier that is set on top of a plain value of a write that is still open
// remembers that write. If the write turns out not to be stored (rolled back,
// failed or of unknown result), the value of the column with all its modifiers
// is one plain change again. Modifiers whose base is stored stay pending.

import "slices"

// openAbsoluteWrite returns the open write that stored the current value of the
// column as a plain one, or nil.
func (m *Record) openAbsoluteWrite(column string) *baseWrite {
	if m.base == nil {
		return nil
	}
	for _, w := range slices.Backward(m.base.writes) {
		// not the writes that left the column out
		absolute, wrote := w.wrote[column]
		_, holds := w.values[column]
		switch {
		case w.state.Load() == writeDropped || !holds:
		case w.wrote == nil: // a loaded value
			return nil
		case !wrote:
		case w.state.Load() == writeOpen && absolute:
			return w
		default:
			return nil
		}
	}

	return nil
}

// lostBase reports whether the write of the base is known not to be stored.
func (f fieldModifier) lostBase() bool {
	return f.over != nil && f.over.state.Load() == writeDropped
}

// dropBase ends the modifiers of the column: its value is a plain change, which
// takes over the one of the write that didn't store it and the operations of the
// modifiers, so that a copy which has them doesn't apply them again.
func (m *Record) dropBase(column string, w *baseWrite) {
	m.settle() // with the modifiers
	covers := append([]*patchOpID{w.values[column].change}, m.modifiers[column].ids...)
	m.setModifier(column, nil)

	if m.changes != nil {
		m.changes.mu.Lock()
		defer m.changes.mu.Unlock()
		m.changes.set(column, m.rawValue(column))
		m.changes.columns[column].id.covers = covers
	}
}

// dropRolledBackBases ends the modifiers whose base write ended unstored. With
// stores of copies, only the locked row tells whether one of them has stored the
// value of the base, see dropUnstoredBases.
func (m *Record) dropRolledBackBases() {
	if s := m.sharedSet(); s != nil && s.hasMarks() {
		return
	}
	for column, modifier := range m.modifiers {
		if modifier.lostBase() {
			m.dropBase(column, modifier.over)
		}
	}
}

// awaitsBase reports whether only the database knows whether the base of a
// modifier is stored: it was written by another transaction that was open.
func (m *Record) awaitsBase(app App) bool {
	tx := appTx(app)
	for _, modifier := range m.modifiers {
		if w := modifier.over; w != nil && w.state.Load() == writeOpen && w.tx != tx {
			return true
		}
	}

	return false
}

// dropUnstoredBases is dropRolledBackBases for a transaction that holds the row,
// which asks the database about the writes that aren't completed. others are the
// stores of the copies: a base value that one of them has stored stays one, and
// the modifiers on it stay pending.
func (m *Record) dropUnstoredBases(txApp App, others *copyStores) error {
	writers := &writerStatus{db: txApp.NonconcurrentDB()}
	for column, modifier := range m.modifiers {
		w := modifier.over
		if w == nil {
			continue
		}
		lost := modifier.lostBase()
		if !lost && w.state.Load() == writeOpen && w.writer.sub != "" {
			stored, err := writers.stored(w.writer)
			if err != nil {
				return err
			}
			lost = !stored
		}
		switch {
		case !lost:
		case others.has(w.values[column].change):
			modifier.over = nil
			m.setModifier(column, &modifier)
		default:
			m.dropBase(column, w)
		}
	}

	return nil
}
