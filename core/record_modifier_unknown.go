package core

// ruxbase: a "+" or "-" modifier is applied at most once. If a write of a request
// record that contains one ends with an unknown result, and the transaction of
// the write wasn't read (see [recordArm]), there is no way to tell whether it
// was stored: others can have changed the value back. A later save of the record
// or of a copy that would store that operation fails, until the field is set to
// another value or the record is loaded again.

import "errors"

var errOutcomeUnknown = errors.New("the outcome of an earlier save of the record isn't known, reload the record before saving it again")

// refuseUnknownOps returns an error if a save of the record would store a
// modifier operation whose earlier write has an unknown result.
func (m *Record) refuseUnknownOps(app App) error {
	for _, modifier := range m.pendingModifiers(app, nil) {
		if err := m.refuseUnknown(modifier.ids); err != nil {
			return err
		}
	}

	return nil
}

// refuseUnknown returns an error if one of ops, which a save is about to apply,
// is of a write with an unknown result. A save on the locked row asks again: it
// can find the plain value under a modifier stored, which only then makes the
// modifier one that is applied to the row.
func (m *Record) refuseUnknown(ops []*patchOpID) error {
	for _, op := range ops {
		if op != nil && op.unknown.Load() && !m.hasWriter(op) {
			return errOutcomeUnknown
		}
	}

	return nil
}

// hasWriter reports whether the transaction of a write of the operation was
// read, so that its status tells whether it is stored.
func (m *Record) hasWriter(op *patchOpID) bool {
	m.arm.mu.Lock()
	defer m.arm.mu.Unlock()
	_, ok := m.arm.applied[opRow{op, m.rowKey()}]

	return ok
}

// opsIn returns the modifier operations that a write of data by app stores.
func (m *Record) opsIn(app App, data map[string]any, others *copyStores) []*patchOpID {
	var result []*patchOpID
	for name, modifier := range m.pendingModifiers(app, others) {
		if _, ok := data[name]; ok {
			result = append(result, modifier.ids...)
		}
	}

	return result
}

// trackOutcome is called after the statement that stores ops. Its error, or
// that of the commit of its transaction, can leave the result unknown.
func trackOutcome(app App, ops []*patchOpID, writeErr error) {
	if len(ops) == 0 {
		return
	}
	unknown := func() {
		for _, op := range ops {
			if op != nil {
				op.unknown.Store(true)
			}
		}
	}

	info := mainTxInfo(app)
	if info == nil {
		if writeErr != nil && isOutcomeUnknownError(writeErr) {
			unknown()
		}
		return
	}
	if writeErr != nil { // the transaction rolls the statement back
		return
	}
	info.onSettle(func(txErr error) {
		if isUnknownCommitError(txErr) {
			unknown()
		}
	})
}
