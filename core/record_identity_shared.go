package core

// ruxbase: a change that a record and its copies share is not stored again by
// one of them after another writer replaced it.
//
// The values that they write are kept in a set, which is created when a request
// record is copied, when a record with an unstored email or password is, or when
// the result of a commit is unknown.

import (
	"slices"
	"sync"
	"sync/atomic"
)

// sharedWrites are the writes of a record and its copies (see
// record_change_shared.go).
type sharedWrites struct {
	mu    sync.Mutex
	marks []changeMark
	seen  map[markKey]bool
	held  atomic.Bool // the record was copied with a value that wasn't stored
}

func (m *Record) sharedSet() *sharedWrites {
	s, _ := m.sharedIdentity.Load().(*sharedWrites)
	return s
}

// guardsColumn reports whether the column is an identity one that a guarded
// record must not store again after it was replaced.
func (m *Record) guardsColumn(column string) bool {
	return m.changedIdentity != nil && m.collection.IsAuth() &&
		column != FieldNameVerified && slices.Contains(loginIdentityFields, column)
}

// sharesColumn reports whether a change of the column is tracked in the set.
func (m *Record) sharesColumn(column string) bool {
	if m.guardsColumn(column) {
		return true
	}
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
// several goroutines at the same time. The writes that are still open go to the
// set, so that a copy which is saved on its own asks the database about them.
func (m *Record) shareWrites(clone *Record) {
	if !m.keepsIdentity() && !m.isRequestRecord() {
		return
	}
	clone.generatedKey = m.generatedKey

	s := m.sharedSet()
	held := s != nil && s.held.Load()
	if !held {
		held = m.holdsChange()
	}
	// the copies of a request record always share what they store
	if s == nil && (held || m.isRequestRecord()) {
		m.sharedIdentity.CompareAndSwap(nil, &sharedWrites{})
		s = m.sharedSet()
	}
	if s == nil {
		return
	}
	if held {
		s.held.Store(true)
	}
	m.addOpenWrites(s)
	clone.sharedIdentity.Store(s)
}

// addOpenWrites adds the writes that weren't completed when the copy was taken.
func (m *Record) addOpenWrites(s *sharedWrites) {
	if m.base == nil {
		return
	}
	for _, w := range m.base.writes {
		if w.state.Load() != writeOpen {
			continue
		}
		var marks []changeMark
		for column, value := range w.values {
			sent, err := m.driverForm(column, value.sent)
			row, rowErr := m.driverForm(column, value.stored)
			if err == nil && rowErr == nil && m.marked(s, column) {
				mark := changeMark{
					value.change, w.row, column, sent, row, value.seq, w.writer, w.outcome, w.known[column],
				}
				marks = append(append(marks, mark), m.historyMarks(w.ops, mark)...)
			}
		}
		s.add(marks)
		if m.arm != nil {
			m.arm.register(w.ops, w.row, w.writer)
		}
	}
}

// marked reports whether a write of the column is kept in the set: the identity
// values only for a record that was copied with an unstored one.
func (m *Record) marked(s *sharedWrites, column string) bool {
	if m.collection.IsAuth() && slices.Contains(loginIdentityFields, column) {
		// a guarded record has no base that would tell it what it stored
		return m.guardsColumn(column) || (s.held.Load() && m.tracks(column))
	}

	return m.changeableField(column) != nil
}

// storedValues returns the written values that the record holds, without the
// ones that only its model chose.
func (m *Record) storedValues(data map[string]any) map[string]any {
	values := map[string]any{}
	for name, value := range data {
		if (m.tracks(name) || m.guardsColumn(name)) && !m.chosenByModel(name, value) {
			values[name] = value
		}
	}

	return values
}

// share adds the write to the set.
func (m *Record) share(s *sharedWrites, write *recordWrite, writer opWriter, outcome *writeOutcome) {
	var marks []changeMark
	row := m.rowKey()
	for column, value := range m.storedValues(write.stored()) {
		if !m.marked(s, column) {
			continue
		}
		stored := value
		if write.row != nil {
			if form, err := m.driverForm(column, write.row.GetRaw(column)); err == nil {
				stored = form
			}
		}
		mark := changeMark{
			write.changes[column], row, column, privateValue(value), privateValue(stored), write.seq, writer, outcome,
			write.known[column],
		}
		marks = append(append(marks, mark), m.historyMarks(write.ops, mark)...)
	}
	s.add(marks)
}

// shareUnknown registers a write whose commit has an unknown result: the record
// doesn't take it as stored, and doesn't write it again over a later value.
func (m *Record) shareUnknown(write *recordWrite, writer opWriter, outcome *writeOutcome) {
	outcome.unknown.Store(true)
	if write.known == nil {
		write.known = knownValues(m, write.columns)
	}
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
	write.known = knownValues(m, write.columns) // before the write is the base

	info := mainTxInfo(txApp)
	s := m.sharedSet()
	if s != nil {
		if info != nil {
			if write.writer.sub == "" {
				var err error
				if write.writer, _, err = writerOfRow(txApp, table, id); err != nil {
					return err
				}
			}
			writer = write.writer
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
