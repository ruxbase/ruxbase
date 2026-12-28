package core

// ruxbase: a change that a record and its copies share is not stored again by
// one of them after another writer replaced it.
//
// The values that they write are kept in a set, which is created only when a
// record with an unstored change is copied (of the email or password for a record
// that isn't a request record), or when the result of a commit is unknown.

import (
	"encoding/json/v2"
	"slices"
	"sync"
	"sync/atomic"
)

type sharedValue struct{ column, value string }

// sharedWrite is one write of a value.
type sharedWrite struct {
	stored     any          // the value as the row had it
	rolledBack *atomic.Bool // set when its transaction is rolled back
}

// sharedWrites are the values written by a record and its copies.
type sharedWrites struct {
	mu    sync.Mutex
	marks map[sharedValue][]sharedWrite
}

// valueKey returns a comparable form of a driver value.
func valueKey(value any) (string, bool) {
	raw, err := json.Marshal(value, json.Deterministic(true))
	return string(raw), err == nil
}

// add remembers the written values, stored has the ones of the row.
func (s *sharedWrites) add(values, stored map[string]any, rolledBack *atomic.Bool) {
	s.mu.Lock()
	defer s.mu.Unlock()

	for column, value := range values {
		key, ok := valueKey(value)
		if !ok {
			continue
		}
		if s.marks == nil {
			s.marks = map[sharedValue][]sharedWrite{}
		}
		row, found := stored[column]
		if !found {
			row = value
		}
		k := sharedValue{column, key}
		s.marks[k] = append(s.marks[k], sharedWrite{row, rolledBack})
	}
}

// replaced reports whether the value was written, not rolled back, and the row
// doesn't have it anymore.
func (s *sharedWrites) replaced(column string, value, stored any) bool {
	key, ok := valueKey(value)
	if s == nil || !ok || areValuesEqual(value, stored) {
		return false
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	written := false
	for _, mark := range s.marks[sharedValue{column, key}] {
		if mark.rolledBack.Load() {
			continue
		}
		if areValuesEqual(mark.stored, stored) {
			return false
		}
		written = true
	}

	return written
}

func (m *Record) sharedSet() *sharedWrites {
	s, _ := m.sharedIdentity.Load().(*sharedWrites)
	return s
}

// sharesColumn reports whether a change of the column is tracked in the set.
func (m *Record) sharesColumn(column string) bool {
	if m.isRequestRecord() {
		return m.tracks(column)
	}

	return m.keepsIdentity() && (column == FieldNameEmail || column == FieldNamePassword)
}

// holdsChange reports whether a value of the record differs from its committed
// base.
func (m *Record) holdsChange() bool {
	for _, field := range m.collection.Fields {
		column := field.GetName()
		if !m.sharesColumn(column) {
			continue
		}
		var base baseValue
		found := false
		if m.base != nil {
			base, found = m.base.committed[column]
		}
		if !found {
			base = m.loadedValue(column)
		}
		value, err := m.driverForm(column, m.GetRaw(column))
		known, knownErr := m.driverForm(column, base.sent)
		if err != nil || knownErr != nil || !areValuesEqual(value, known) {
			return true
		}
	}

	return false
}

// shareWrites is called when the record is copied to clone, which can happen in
// several goroutines at the same time.
func (m *Record) shareWrites(clone *Record) {
	if !m.keepsIdentity() && !m.isRequestRecord() {
		return
	}
	clone.generatedKey = m.generatedKey

	s := m.sharedSet()
	if s == nil {
		if !m.holdsChange() {
			return
		}
		s = &sharedWrites{}
		m.addOpenWrites(s)
		if !m.sharedIdentity.CompareAndSwap(nil, s) {
			s = m.sharedSet()
		}
	}
	clone.sharedIdentity.Store(s)
}

// addOpenWrites adds the writes of an open transaction that were made before
// the copy.
func (m *Record) addOpenWrites(s *sharedWrites) {
	if m.base == nil {
		return
	}
	for _, w := range m.base.writes {
		if w.state.Load() != writeOpen {
			continue
		}
		values, stored := map[string]any{}, map[string]any{}
		for column, value := range w.values {
			sent, err := m.driverForm(column, value.sent)
			row, rowErr := m.driverForm(column, value.stored)
			if err == nil && rowErr == nil {
				values[column], stored[column] = sent, row
			}
		}
		s.add(values, stored, &w.rolledBack)
	}
}

// markSharedWrite registers the written values, row is the written row if it is
// known. It must be called by the transaction that holds the row, so that a copy
// which waits for it sees them.
//
// Without copies they are registered only if the result of the commit is unknown:
// then the record doesn't take them as stored and doesn't write them again over a
// later value.
func (m *Record) markSharedWrite(txApp App, data map[string]any, row *Record) {
	written := m.ownValues(data)
	if len(written) == 0 {
		return
	}
	stored := map[string]any{}
	if row != nil {
		for column := range written {
			if value, err := m.driverForm(column, row.GetRaw(column)); err == nil {
				stored[column] = value
			}
		}
	}

	rolledBack := new(atomic.Bool)
	s := m.sharedSet()
	if s != nil {
		s.add(written, stored, rolledBack)
	}

	info := mainTxInfo(txApp)
	if info == nil {
		return
	}
	info.onSettle(func(txErr error) {
		switch {
		case txErr == nil:
		case !isUnknownCommitError(txErr):
			rolledBack.Store(true)
		case s == nil:
			m.sharedIdentity.CompareAndSwap(nil, &sharedWrites{})
			m.sharedSet().add(written, stored, rolledBack)
		}
	})
}

// dropReplaced removes from data the changes that the record or one of its
// copies has stored and that were replaced since. row is the locked row. The
// identity columns have their own rules, see resolveCredentials.
func (m *Record) dropReplaced(app App, data map[string]any, row *Record) {
	s := m.sharedSet()
	if s == nil {
		return
	}
	pending := m.pendingModifiers(app)
	for name, value := range data {
		if _, ok := pending[name]; ok || !m.tracks(name) || (m.collection.IsAuth() && slices.Contains(loginIdentityFields, name)) {
			continue
		}
		stored, err := m.driverForm(name, row.GetRaw(name))
		if err != nil || m.chosenByModel(name, value) || m.equalsBase(app, name, stored) {
			continue
		}
		if s.replaced(name, value, stored) {
			delete(data, name)
		}
	}
}
