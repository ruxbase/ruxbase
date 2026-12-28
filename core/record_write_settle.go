package core

// ruxbase: the state of a request record after a save (see record_write.go)

import "slices"

// finish puts the written values in the record and loads the
// values of others once the write is committed. A rollback restores both.
func (w *requestSave) finish(app App, result *recordWrite) {
	record, arm, claimed := w.record, w.record.arm, w.claimed

	load := record.loader(result)
	// only the verified state of the address of the instance
	if result.row != nil && record.collection.IsAuth() && result.row.Email() != record.Email() {
		delete(result.derived, FieldNameVerified)
	}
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
		m.loadStored(result, current)
	}
}

// loadStored puts the stored values in the columns of current that weren't
// changed since. The email and verified state of an auth record are a pair:
// the state is only loaded with its address.
func (m *Record) loadStored(result *recordWrite, current map[string]any) {
	loaded := map[string]baseValue{}
	unchanged := func(field Field) bool {
		value, ok := current[field.GetName()]
		return ok && sameValue(field, m.GetRaw(field.GetName()), value)
	}
	load := func(field Field) {
		name := field.GetName()
		stored := result.row.GetRaw(name)
		if !sameValue(field, current[name], stored) {
			m.data.Set(name, stored)
			m.keepChange(name)
		}
		if !m.tracks(name) {
			return
		}
		known := privateValue(stored)
		if slices.Contains(loginIdentityFields, name) {
			known = identityValue(stored)
		}
		loaded[name] = baseValue{known, known, result.changes[name], result.seq}
	}

	var verified Field
	if m.collection.IsAuth() {
		verified = m.collection.Fields.GetByName(FieldNameVerified)
	}
	for _, field := range m.collection.Fields {
		name := field.GetName()
		if (verified != nil && name == FieldNameVerified) || !unchanged(field) {
			continue
		}
		if verified != nil && name == FieldNameEmail && result.row.Email() != m.Email() && !unchanged(verified) {
			continue
		}
		load(field)
	}
	if verified != nil && unchanged(verified) && result.row.Email() == m.Email() {
		load(verified)
	}
	m.addCommittedBase(loaded)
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
