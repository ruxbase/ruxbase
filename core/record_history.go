package core

// ruxbase: a modified column of a request record is a history: a plain change,
// or none for the loaded value, and the modifier operations set on it.
//
// Every save decides afresh, with what it sees. While the plain change isn't
// stored, the value of the column is written as a plain one, which stores the
// change and the operations. Afterwards the operations that aren't stored are
// applied to the value of the row.

import "slices"

// plainChange returns the current change of the column, the one under the
// modifiers that are set next (without an id if there is none).
func (m *Record) plainChange(column string) columnChange {
	m.currentChanges() // the ones in place

	if m.changes == nil {
		return columnChange{}
	}
	m.changes.mu.Lock()
	defer m.changes.mu.Unlock()

	return m.changes.columns[column]
}

// isStored reports whether the plain change is stored, as seen by app. stored
// are the own stores and others, under the row lock, the ones of the copies.
func (m *Record) isStored(app App, column string, x columnChange, stored map[*patchOpID]bool, others *copyStores) bool {
	if x.id == nil || stored[x.id] {
		return true
	}
	value, err := m.driverForm(column, x.value)

	return err == nil && m.nothingToWrite(app, column, value, x.id, others)
}

// relativeModifiers returns the modifiers that apply to the value of the row.
// The other columns with modifiers have a plain value to write.
func (m *Record) relativeModifiers(app App, others *copyStores) map[string]fieldModifier {
	if len(m.modifiers) == 0 {
		return nil
	}
	stored := m.ownOps(app)
	result := map[string]fieldModifier{}
	for name, modifier := range m.modifiers {
		if m.isStored(app, name, modifier.plain, stored, others) {
			result[name] = modifier
		}
	}

	return result
}

// takenOps adds to the applied operations of a write the ids that it takes care
// of besides them: the plain change of each history, all the operations of one
// whose value is written as a plain one and the ones that a copy has stored.
func (m *Record) takenOps(app App, applied []*patchOpID, others *copyStores) []*patchOpID {
	relative := m.relativeModifiers(app, others)
	for name, modifier := range m.modifiers {
		if modifier.plain.id != nil {
			applied = append(applied, modifier.plain.id)
		}
		_, isRelative := relative[name]
		for _, id := range modifier.ids {
			if !isRelative || others.has(id) {
				applied = append(applied, id)
			}
		}
	}

	return applied
}

// historyMarks returns mark, of the column, once for each id of its history that
// the write has taken care of, so that the copies know that it is stored.
func (m *Record) historyMarks(ops []*patchOpID, mark changeMark) []changeMark {
	modifier, ok := m.modifiers[mark.column]
	if !ok {
		return nil
	}
	var result []changeMark
	for _, id := range append(slices.Clone(modifier.ids), modifier.plain.id) {
		if id != nil && slices.Contains(ops, id) {
			mark.change = id
			result = append(result, mark)
		}
	}

	return result
}

// awaitsOpenWrite reports whether only the database knows what is stored for a
// modifier: a write of another transaction was open.
func (m *Record) awaitsOpenWrite(app App) bool {
	if len(m.modifiers) == 0 || m.base == nil {
		return false
	}
	tx := appTx(app)

	return slices.ContainsFunc(m.base.writes, func(w *baseWrite) bool {
		return w.state.Load() == writeOpen && w.tx != tx
	})
}

// addOpenStores adds to the stores the operations of the own writes of another
// transaction that the database knows as stored, eg. right after its commit.
func (m *Record) addOpenStores(result *copyStores, writers *writerStatus, tx any) error {
	if m.base == nil {
		return nil
	}
	for _, w := range m.base.writes {
		if w.state.Load() != writeOpen || w.tx == tx || w.writer.sub == "" || w.row != m.rowKey() {
			continue
		}
		done, err := writers.stored(w.writer)
		if err != nil {
			return err
		}
		if done {
			for _, op := range w.ops {
				result.addChange(op)
			}
		}
	}

	return nil
}
