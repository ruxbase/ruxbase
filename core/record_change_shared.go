package core

// ruxbase: what a record and its copies have stored: the changes of the columns
// (see record_change.go) and the values of the identity columns. It is kept in
// the shared write set and read with the row locked, where the database tells
// which of the writes are stored.

import (
	"slices"
	"strconv"
	"sync"
	"sync/atomic"
)

// writeSeq orders the writes of request records.
var writeSeq atomic.Uint64

// writeOutcome is shared by the marks of one write.
type writeOutcome struct {
	rolledBack atomic.Bool // set unless the result of the commit isn't known
	unknown    atomic.Bool
	found      sync.Map // the columns for which an unknown write was found stored
}

// changeMark is one stored column.
type changeMark struct {
	change      *patchOpID // nil if the value wasn't a change
	row, column string
	value       any // in the database form
	stored      any // the value as the row had it
	seq         uint64
	writer      opWriter // empty without a transaction, or if it wasn't read
	outcome     *writeOutcome
}

// markKey identifies a mark of one write.
type markKey struct {
	change  *patchOpID
	column  string
	outcome *writeOutcome
}

// writtenBy returns the writer of a row version from its xmin and the top level
// id of the transaction that wrote it.
//
// xmin has only the low 32 bits of the id of the savepoint: they are added to
// the top level id (a savepoint is never older).
func writtenBy(top, xmin string) opWriter {
	const low32, maxDistance = 1 << 32, 1 << 31

	t, topErr := strconv.ParseUint(top, 10, 64)
	x, xminErr := strconv.ParseUint(xmin, 10, 64)
	if topErr != nil || xminErr != nil {
		return opWriter{}
	}
	distance := (x + low32 - t%low32) % low32
	if distance >= maxDistance {
		return opWriter{}
	}

	return opWriter{top, strconv.FormatUint(t+distance, 10)}
}

// add appends the marks that the set doesn't have.
func (s *sharedWrites) add(marks []changeMark) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if s.seen == nil {
		s.seen = map[markKey]bool{}
	}
	for _, mark := range marks {
		key := markKey{mark.change, mark.column, mark.outcome}
		if !s.seen[key] {
			s.seen[key] = true
			s.marks = append(s.marks, mark)
		}
	}
}

func (s *sharedWrites) all() []changeMark {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.marks)
}

func (s *sharedWrites) hasMarks() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.marks) > 0
}

// copyStores are the stores of a record and its copies that the writing
// transaction sees.
type copyStores struct {
	marks   []changeMark
	changes map[*patchOpID]bool
	latest  map[string]changeMark // by column
}

// addChange adds a stored change or modifier operation.
func (c *copyStores) addChange(change *patchOpID) {
	if change != nil {
		c.changes[change] = true
	}
}

func (c *copyStores) has(change *patchOpID) bool {
	return c != nil && c.changes[change]
}

// replacedAfter reports whether a copy stored another value after the base one.
func (c *copyStores) replacedAfter(column string, baseSeq uint64, value any) bool {
	if c == nil {
		return false
	}
	mark, ok := c.latest[column]

	return ok && mark.seq > baseSeq && !areValuesEqual(mark.value, value)
}

// otherWrittenAfter reports whether a copy stored another value than the known
// one (in the database form) after the base write.
func (c *copyStores) otherWrittenAfter(column string, baseSeq uint64, known any) bool {
	return c != nil && slices.ContainsFunc(c.marks, func(mark changeMark) bool {
		return mark.column == column && mark.seq > baseSeq && !areValuesEqual(mark.value, known)
	})
}

// replaced reports whether the value was written and the row doesn't have it
// anymore.
func (c *copyStores) replaced(column string, value, stored any) bool {
	if c == nil || areValuesEqual(value, stored) {
		return false
	}

	written := false
	for _, mark := range c.marks {
		if mark.column != column || !areValuesEqual(mark.value, value) {
			continue
		}
		if areValuesEqual(mark.stored, stored) {
			return false
		}
		written = true
	}

	return written
}

// needsLock reports whether a save of the record has to read the stores of its
// copies on the locked row.
func (m *Record) needsLock(app App) bool {
	s := m.sharedSet()
	return s != nil && (s.held.Load() || s.hasMarks() || appTx(app) != nil)
}

// copyStores returns what the record and its copies have stored in the locked
// row. txApp must hold its lock, stored returns its values.
//
// A write whose transaction wasn't read and whose commit has an unknown result
// counts as stored as described for foundStored.
func (m *Record) copyStores(txApp App, stored func(column string) (any, bool)) (*copyStores, error) {
	s := m.sharedSet()
	if s == nil && m.base == nil {
		return nil, nil
	}

	result := &copyStores{changes: map[*patchOpID]bool{}, latest: map[string]changeMark{}}
	writers := &writerStatus{db: txApp.NonconcurrentDB()}
	key := m.rowKey()

	if err := m.addOpenStores(result, writers, appTx(txApp)); err != nil {
		return nil, err
	}
	if s == nil {
		return result, nil
	}
	for _, mark := range s.all() {
		if mark.row != key || mark.outcome.rolledBack.Load() {
			continue
		}
		done := true
		switch {
		case mark.writer.sub != "":
			var err error
			if done, err = writers.stored(mark.writer); err != nil {
				return nil, err
			}
		case mark.outcome.unknown.Load():
			done = m.foundStored(txApp, mark, stored)
		}
		if !done {
			continue
		}
		result.marks = append(result.marks, mark)
		result.addChange(mark.change)
		if mark.seq >= result.latest[mark.column].seq {
			result.latest[mark.column] = mark
		}
	}

	return result, nil
}

// foundStored reports whether a write with an unknown result, of which only the
// values can tell, counts as stored for the column of mark: if the row no longer
// has the base value, or a committed save has found that before. So all that the
// write stored in the column gets the same answer from then on.
func (m *Record) foundStored(txApp App, mark changeMark, stored func(column string) (any, bool)) bool {
	if _, ok := mark.outcome.found.Load(mark.column); ok {
		return true
	}
	raw, ok := stored(mark.column)
	if !ok {
		return true // the column wasn't read, nothing was found
	}
	if m.equalsBaseValue(txApp, mark.column, raw) {
		return false
	}
	if info := mainTxInfo(txApp); info != nil {
		info.onSettle(func(txErr error) {
			if txErr == nil {
				mark.outcome.found.Store(mark.column, true)
			}
		})
	}

	return true
}

// rowValues returns the values of a locked row for copyStores.
func rowValues(row *Record) func(string) (any, bool) {
	return func(column string) (any, bool) { return row.GetRaw(column), true }
}

// equalsBaseValue reports whether the raw stored value is the base one.
func (m *Record) equalsBaseValue(app App, column string, raw any) bool {
	value, err := m.driverForm(column, raw)
	return err == nil && m.equalsBase(app, column, value)
}
