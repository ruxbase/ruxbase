package core

// ruxbase: the changes of a request record.
//
// Each time the value of a column, other than an identity column of an auth
// record, becomes another one through the instance, that is a new change with
// its own id. The copies of the record take it over with the same id. A save
// writes a change until the instance or one of its copies has stored it: what
// others write afterwards stays. A load, a store and the values that are read
// from the database are not changes.

import (
	"maps"
	"slices"
	"sync"

	"github.com/AbdullahZaher/ruxbase/tools/filesystem"
	"github.com/AbdullahZaher/ruxbase/tools/types"
)

// columnChange is the last change of a column.
type columnChange struct {
	id    *patchOpID
	value any // a private copy, to see a change that is made in place
}

type recordChanges struct {
	mu      sync.Mutex // the copies of a record can be taken concurrently
	columns map[string]columnChange
}

// privateValue copies a value that can be changed in place.
func privateValue(value any) any {
	switch v := value.(type) {
	case types.JSONRaw:
		return slices.Clone(v)
	case []string:
		return slices.Clone(v)
	case []float32:
		return slices.Clone(v)
	case types.JSONArray[string]:
		return slices.Clone(v)
	case []any:
		return slices.Clone(v)
	case []*filesystem.File:
		return slices.Clone(v)
	}

	return copyFieldValue(value)
}

// trackChanges starts to track the changes of a freshly loaded record. The
// loaded values that can be changed in place get a copy of their own.
func (m *Record) trackChanges() {
	if m.changes != nil {
		return
	}
	m.changes = &recordChanges{}

	original := maps.Clone(m.originalData)
	for name, value := range m.originalData {
		switch value.(type) {
		case types.JSONRaw, []string, []float32, types.JSONArray[string], []any:
			m.data.Set(name, m.rawValue(name)) // the record keeps the value
			original[name] = privateValue(value)
		}
	}
	m.originalData = original
}

// changeableField returns the field of a column whose changes have ids.
func (m *Record) changeableField(column string) Field {
	if column == idColumn || (m.collection.IsAuth() && slices.Contains(loginIdentityFields, column)) {
		return nil
	}

	return m.collection.Fields.GetByName(column)
}

// set must be called with the lock held.
func (c *recordChanges) set(column string, value any) {
	if c.columns == nil {
		c.columns = map[string]columnChange{}
	}
	c.columns[column] = columnChange{new(patchOpID), privateValue(value)}
}

// noteChange is called before the value of a column is set.
func (m *Record) noteChange(column string, value any) {
	if m.changes == nil {
		return
	}
	field := m.changeableField(column)
	if field == nil || sameValue(field, m.rawValue(column), value) {
		return
	}

	m.changes.mu.Lock()
	defer m.changes.mu.Unlock()
	m.changes.set(column, value)
}

// keepChange is called after a value that isn't a change was put in the record,
// eg. a stored one.
func (m *Record) keepChange(column string) {
	if m.changes == nil {
		return
	}

	m.changes.mu.Lock()
	defer m.changes.mu.Unlock()
	if change, ok := m.changes.columns[column]; ok {
		change.value = privateValue(m.rawValue(column))
		m.changes.columns[column] = change
	}
}

// currentChanges returns the ids of the last changes. A value that was changed
// in place gets its id now.
func (m *Record) currentChanges() map[string]*patchOpID {
	if m.changes == nil {
		return nil
	}

	m.changes.mu.Lock()
	defer m.changes.mu.Unlock()

	result := map[string]*patchOpID{}
	for _, field := range m.collection.Fields {
		column := field.GetName()
		if m.changeableField(column) == nil {
			continue
		}
		value := m.rawValue(column)
		change, ok := m.changes.columns[column]
		known := change.value
		if !ok {
			known = m.latestValue(column)
		}
		if !sameValue(field, value, known) {
			m.changes.set(column, value)
		}
		if change, ok = m.changes.columns[column]; ok {
			result[column] = change.id
		}
	}

	return result
}

// copyChanges gives the record the changes of the source, with the same ids.
func (m *Record) copyChanges(source *Record) {
	if source.changes == nil {
		return
	}
	source.currentChanges() // the ones in place

	source.changes.mu.Lock()
	defer source.changes.mu.Unlock()
	m.changes = &recordChanges{columns: maps.Clone(source.changes.columns)}
}

// omitBaseValues removes from data the tracked columns that there is nothing to
// write for. others are the stores of the copies, if the row is locked. It
// returns the changes that a write of data takes care of.
//
// The columns with modifiers that the record hasn't stored yet are kept.
func (m *Record) omitBaseValues(app App, data map[string]any, others *copyStores) map[string]*patchOpID {
	pending := m.pendingModifiers(app, others)
	changes := m.currentChanges()
	for name, value := range data {
		if _, ok := pending[name]; ok || !m.tracks(name) || m.chosenByModel(name, value) {
			continue
		}
		if m.nothingToWrite(app, name, value, changes[name], others) {
			delete(data, name)
		}
	}

	return changes
}

// nothingToWrite reports whether the change of the column was stored before, or
// whether its value is the base one and no copy has stored another since.
func (m *Record) nothingToWrite(app App, column string, value any, change *patchOpID, others *copyStores) bool {
	base, _ := m.baseOf(app, column)
	if change != nil && (base.change == change || others.has(change)) {
		return true
	}
	if !m.equalsBase(app, column, value) {
		return false
	}

	return change == nil || !others.replacedAfter(column, base.seq, value)
}

// leftOut reports whether a save of app is sure to leave the column out: the
// record has stored its change and has no modifier to apply.
func (m *Record) leftOut(app App, column string) bool {
	if !m.isRequestRecord() {
		return false
	}
	change := m.currentChanges()[column]
	base, _ := m.baseOf(app, column)
	_, pending := m.pendingModifiers(app, nil)[column]

	return change != nil && base.change == change && !pending
}

// keepChanges returns a func that puts the current changes back.
func (m *Record) keepChanges() func() {
	if m.changes == nil {
		return func() {}
	}

	m.changes.mu.Lock()
	defer m.changes.mu.Unlock()
	columns := maps.Clone(m.changes.columns)

	return func() {
		m.changes.mu.Lock()
		defer m.changes.mu.Unlock()
		m.changes.columns = columns
	}
}
