package core

// ruxbase: an email or password change that a record and its copies share is not
// stored again by one of them after another writer replaced it.
//
// The values that they write are kept in a set, which is created only when a
// record with an unstored email or password change is copied, or when the result
// of a commit is unknown.

import (
	"sync"
	"sync/atomic"
)

type sharedValue struct{ column, value string }

// sharedWrites are the identity values written by a record and its copies.
type sharedWrites struct {
	mu sync.Mutex
	// one mark per write, set when its transaction is rolled back
	marks map[sharedValue][]*atomic.Bool
}

func (s *sharedWrites) add(data map[string]any, rolledBack *atomic.Bool) {
	s.mu.Lock()
	defer s.mu.Unlock()

	for _, column := range []string{FieldNameEmail, FieldNamePassword, FieldNameTokenKey} {
		if value, ok := data[column].(string); ok {
			if s.marks == nil {
				s.marks = map[sharedValue][]*atomic.Bool{}
			}
			key := sharedValue{column, value}
			s.marks[key] = append(s.marks[key], rolledBack)
		}
	}
}

// wrote reports whether the value was written and not rolled back.
func (s *sharedWrites) wrote(column string, value any) bool {
	text, ok := value.(string)
	if s == nil || !ok {
		return false
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	for _, rolledBack := range s.marks[sharedValue{column, text}] {
		if !rolledBack.Load() {
			return true
		}
	}

	return false
}

func (m *Record) sharedSet() *sharedWrites {
	s, _ := m.sharedIdentity.Load().(*sharedWrites)
	return s
}

// holdsIdentityChange reports whether the email or password of the record
// differs from its committed base.
func (m *Record) holdsIdentityChange() bool {
	for _, column := range []string{FieldNameEmail, FieldNamePassword} {
		var base any
		var found bool
		if m.identityBase != nil {
			base, found = m.identityBase.committed[column]
		}
		if !found {
			base = identityValue(m.originalData[column])
		}
		if !areValuesEqual(identityValue(m.GetRaw(column)), base) {
			return true
		}
	}

	return false
}

// shareIdentityWrites is called when the record is copied to clone, which can
// happen in several goroutines at the same time.
func (m *Record) shareIdentityWrites(clone *Record) {
	if !m.keepsIdentity() {
		return
	}
	clone.generatedKey = m.generatedKey

	s := m.sharedSet()
	if s == nil {
		if !m.holdsIdentityChange() {
			return
		}
		s = &sharedWrites{}
		// the writes of an open transaction that were made before the copy
		if m.identityBase != nil {
			for _, p := range m.identityBase.pending {
				s.add(p.values, p.rolledBack)
			}
		}
		if !m.sharedIdentity.CompareAndSwap(nil, s) {
			s = m.sharedSet()
		}
	}
	clone.sharedIdentity.Store(s)
}

// markSharedWrite registers the written values. It must be called by the
// transaction that holds the row, so that a copy which waits for it sees them.
//
// Without copies they are registered only if the result of the commit is unknown:
// then the record doesn't take them as stored and doesn't write them again over a
// later value.
func (m *Record) markSharedWrite(txApp App, data map[string]any) {
	if !m.keepsIdentity() {
		return
	}
	written := m.ownValues(data)
	if len(written) == 0 {
		return
	}

	rolledBack := new(atomic.Bool)
	s := m.sharedSet()
	if s != nil {
		s.add(written, rolledBack)
	}

	txApp.TxInfo().onSettle(func(txErr error) {
		switch {
		case txErr == nil:
		case !isUnknownCommitError(txErr):
			rolledBack.Store(true)
		case s == nil:
			m.sharedIdentity.CompareAndSwap(nil, &sharedWrites{})
			m.sharedSet().add(written, rolledBack)
		}
	})
}
