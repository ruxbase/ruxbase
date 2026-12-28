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

// sharedWrites are the writes of a record and its copies: the values of the
// identity columns, and the changes of the other ones (see
// record_change_shared.go).
type sharedWrites struct {
	mu      sync.Mutex
	marks   map[sharedValue][]sharedWrite
	changes []changeMark
	held    atomic.Bool // the record was copied with a value that wasn't stored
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
	if s == nil || !s.held.Load() {
		held := m.holdsChange()
		// the copies of a request record always share what they store
		if s == nil && (held || m.isRequestRecord()) {
			m.sharedIdentity.CompareAndSwap(nil, &sharedWrites{})
			s = m.sharedSet()
		}
		if held && s.held.CompareAndSwap(false, true) {
			m.addOpenWrites(s)
		}
	}
	if s != nil {
		clone.sharedIdentity.Store(s)
	}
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
			if !slices.Contains(loginIdentityFields, column) {
				continue // the copy has them in its base
			}
			sent, err := m.driverForm(column, value.sent)
			row, rowErr := m.driverForm(column, value.stored)
			if err == nil && rowErr == nil {
				values[column], stored[column] = sent, row
			}
		}
		s.add(values, stored, &w.rolledBack)
	}
}

// identityValues returns the written values that are shared by value.
func (m *Record) identityValues(write *recordWrite) (values, stored map[string]any) {
	values, stored = m.ownValues(write.stored()), map[string]any{}
	for column := range values {
		if !m.collection.IsAuth() || !slices.Contains(loginIdentityFields, column) {
			delete(values, column)
			continue
		}
		if write.row != nil {
			if value, err := m.driverForm(column, write.row.GetRaw(column)); err == nil {
				stored[column] = value
			}
		}
	}

	return values, stored
}

// share adds the write to the set.
func (m *Record) share(s *sharedWrites, write *recordWrite, writer opWriter, outcome *writeOutcome) {
	values, stored := m.identityValues(write)
	if s.held.Load() {
		s.add(values, stored, &outcome.rolledBack)
	}
	s.addChanges(m.changeMarks(write, writer, outcome))
}

// shareUnknown registers a write whose commit has an unknown result: the record
// doesn't take it as stored, and doesn't write it again over a later value.
func (m *Record) shareUnknown(write *recordWrite, writer opWriter, outcome *writeOutcome) {
	outcome.unknown.Store(true)
	m.sharedIdentity.CompareAndSwap(nil, &sharedWrites{})
	s := m.sharedSet()
	s.held.Store(true)
	m.share(s, write, writer, outcome)
}

// markSharedWrite registers the write of the row for the copies of the record.
// It must be called by the transaction that holds the row, so that a copy which
// waits for it sees it.
//
// Without copies it is registered only if the result of the commit is unknown.
func (m *Record) markSharedWrite(txApp App, table string, id any, write *recordWrite) error {
	outcome := &writeOutcome{}
	var writer opWriter

	info := mainTxInfo(txApp)
	s := m.sharedSet()
	if s != nil {
		if info != nil {
			var err error
			if writer, _, err = writerOfRow(txApp, table, id); err != nil {
				return err
			}
		}
		m.share(s, write, writer, outcome)
	}
	if info == nil {
		return nil
	}
	info.onSettle(func(txErr error) {
		switch {
		case txErr == nil:
		case !isUnknownCommitError(txErr):
			outcome.rolledBack.Store(true)
		case s == nil:
			m.shareUnknown(write, writer, outcome)
		default:
			outcome.unknown.Store(true)
		}
	})

	return nil
}
