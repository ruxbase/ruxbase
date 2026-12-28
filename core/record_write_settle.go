package core

// ruxbase: the state of a request record after a save (see record_write.go)

import "slices"

// finish puts the written values in the record and loads the
// values of others once the write is committed. A rollback restores both.
func (w *requestSave) finish(app App, result *recordWrite) {
	record, arm, claimed := w.record, w.record.arm, w.claimed

	load := record.loader(result)
	write := record.setStored(app, result.derived)

	info := mainTxInfo(app)
	if info == nil {
		load()
		return
	}

	info.onSettle(func(txErr error) {
		if txErr == nil {
			load()
			return
		}
		if write != nil {
			write.rolledBack.Store(true) // before the arm is released
		}
		if claimed {
			arm.spent.Store(false)
		}
	})
}

// setStored puts the stored values of the written columns in the record. In a
// transaction the returned value restores them on rollback.
func (m *Record) setStored(app App, derived map[string]any) *derivedWrite {
	previous := map[string]any{}
	ids := map[string][]*patchOpID{}
	for name, value := range derived {
		previous[name] = m.GetRaw(name)
		if file, ok := m.collection.Fields.GetByName(name).(*FileField); ok {
			previous[name] = file.names(previous[name])
		}
		ids[name] = m.modifiers[name].ids
		m.data.Set(name, value) // keeps the modifiers for a rollback
		m.keepChange(name)
	}

	if mainTxInfo(app) == nil || len(derived) == 0 {
		return nil
	}

	write := &derivedWrite{derived: derived, previous: previous, ids: ids, earlier: m.pendingDerived()}
	m.setDerived(write)

	return write
}

// loader returns a func that shows the stored values of the columns that the
// write didn't store, so that the success hooks, the realtime events and the
// response have the current state. They are the base of the next save.
//
// It skips the columns that were changed meanwhile and does nothing if the
// record was saved or loaded again.
func (m *Record) loader(result *recordWrite) func() {
	if result.missing {
		return func() {}
	}

	epoch := m.epoch
	current := map[string]any{}
	for _, field := range m.collection.Fields {
		name := field.GetName()
		// a login never gets the key of others, its token stays invalid
		if m.loginKey != nil && name == FieldNameTokenKey {
			continue
		}
		if _, written := result.columns[name]; !written && name != idColumn {
			current[name] = m.GetRaw(name)
		}
	}

	return func() {
		if m.epoch > epoch {
			return
		}
		loaded := map[string]baseValue{}
		for _, field := range m.collection.Fields {
			name := field.GetName()
			value, ok := current[name]
			if !ok || !sameValue(field, m.GetRaw(name), value) {
				continue
			}
			stored := result.row.GetRaw(name)
			if !sameValue(field, value, stored) {
				m.data.Set(name, stored)
				m.keepChange(name)
			}
			if !m.tracks(name) {
				continue
			}
			known := privateValue(stored)
			if slices.Contains(loginIdentityFields, name) {
				known = identityValue(stored)
			}
			loaded[name] = baseValue{known, known, result.changes[name], result.seq}
		}
		m.addCommittedBase(loaded)
	}
}

// markSaved is called after each successful update of the record.
func (m *Record) markSaved() {
	m.saved = true
	m.epoch++
}

// setStoredValue puts a value that was read from the database in the record,
// which isn't a change of it.
func (m *Record) setStoredValue(name string, value any) {
	m.settle()
	m.data.Set(name, value)
	m.keepChange(name)
}
