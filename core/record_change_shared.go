package core

// ruxbase: the changes that a record and its copies have stored (see
// record_change.go). They are kept in the shared write set, and read with the row
// locked, so that two copies which are saved at the same time store a change once.

import (
	"slices"
	"sync/atomic"
)

// writeSeq orders the writes of request records.
var writeSeq atomic.Uint64

// writeOutcome is shared by the marks of one write.
type writeOutcome struct {
	rolledBack atomic.Bool
	unknown    atomic.Bool // the result of the commit isn't known
}

// changeMark is one stored column.
type changeMark struct {
	change      *patchOpID // nil if the value wasn't a change
	row, column string
	value       any // in the database form
	seq         uint64
	writer      opWriter // empty if the transaction of the write wasn't read
	outcome     *writeOutcome
}

// copyStores are the stores of a record and its copies that the writing
// transaction sees.
type copyStores struct {
	changes map[*patchOpID]bool
	latest  map[string]changeMark // by column
}

func (c *copyStores) has(change *patchOpID) bool {
	return c != nil && c.changes[change]
}

// replaced reports whether a copy stored another value after the base one.
func (c *copyStores) replaced(column string, baseSeq uint64, value any) bool {
	if c == nil {
		return false
	}
	mark, ok := c.latest[column]

	return ok && mark.seq > baseSeq && !areValuesEqual(mark.value, value)
}

func (s *sharedWrites) addChanges(marks []changeMark) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.changes = append(s.changes, marks...)
}

func (s *sharedWrites) changeMarks() []changeMark {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.changes)
}

func (s *sharedWrites) hasChanges() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.changes) > 0
}

// needsLock reports whether a save of the record has to read the stores of its
// copies on the locked row.
func (m *Record) needsLock(app App) bool {
	s := m.sharedSet()
	return s != nil && (s.held.Load() || s.hasChanges() || appTx(app) != nil)
}

// changeMarks returns the marks of the columns of the write.
func (m *Record) changeMarks(write *recordWrite, writer opWriter, outcome *writeOutcome) []changeMark {
	var result []changeMark
	for column, value := range m.ownValues(write.stored()) {
		if m.changeableField(column) == nil {
			continue
		}
		result = append(result, changeMark{
			write.changes[column], m.rowKey(), column, privateValue(value), write.seq, writer, outcome,
		})
	}

	return result
}

// copyStores returns what the record and its copies have stored in the locked
// row. txApp must hold its lock.
//
// A write whose transaction wasn't read and whose commit has an unknown result
// counts as stored if the row no longer has the base value, as for the identity
// columns.
func (m *Record) copyStores(txApp App, row *Record) (*copyStores, error) {
	s := m.sharedSet()
	if s == nil {
		return nil, nil
	}

	result := &copyStores{changes: map[*patchOpID]bool{}, latest: map[string]changeMark{}}
	writers := &writerStatus{db: txApp.NonconcurrentDB()}
	key := m.rowKey()

	for _, mark := range s.changeMarks() {
		if mark.row != key || mark.outcome.rolledBack.Load() {
			continue
		}
		stored := true
		switch {
		case mark.writer.sub != "":
			var err error
			if stored, err = writers.stored(mark.writer); err != nil {
				return nil, err
			}
		case mark.outcome.unknown.Load():
			stored = !m.equalsBaseValue(txApp, mark.column, row.GetRaw(mark.column))
		}
		if !stored {
			continue
		}
		if mark.change != nil {
			result.changes[mark.change] = true
		}
		if mark.seq >= result.latest[mark.column].seq {
			result.latest[mark.column] = mark
		}
	}

	return result, nil
}

// equalsBaseValue reports whether the raw stored value is the base one.
func (m *Record) equalsBaseValue(app App, column string, raw any) bool {
	value, err := m.driverForm(column, raw)
	return err == nil && m.equalsBase(app, column, value)
}
