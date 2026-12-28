package core

// ruxbase: the guarded write of the built-in updates (see record_write.go)

import (
	"maps"
	"slices"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/AbdullahZaher/ruxbase/tools/store"
)

// loginIdentityFields are the columns that a save of a record loaded by a login
// writes only if the record changed them, so that it can't restore the values
// that were changed by others meanwhile.
var loginIdentityFields = []string{FieldNameEmail, FieldNamePassword, FieldNameTokenKey, FieldNameVerified}

// GuardLoginIdentity makes all saves of a freshly loaded auth record, and of its
// copies, leave out the unchanged email, password, tokenKey and verified columns.
func GuardLoginIdentity(record *Record) {
	if record == nil || record.changedIdentity != nil || record.IsNew() || !record.Collection().IsAuth() {
		return
	}

	original := record.Original()
	changed := store.New[string, bool](nil)
	for _, name := range loginIdentityFields {
		field := record.collection.Fields.GetByName(name)
		if field != nil && !sameValue(field, record.GetRaw(name), original.GetRaw(name)) {
			changed.Set(name, true)
		}
	}
	record.changedIdentity = changed
	record.trackChanges()
	record.loginKey = &loginKey{committed: original.TokenKey()}
}

// markIdentityChange remembers that the value of a guarded column is set to another one.
func (m *Record) markIdentityChange(name string, value any) {
	if m.changedIdentity == nil || !slices.Contains(loginIdentityFields, name) {
		return
	}
	field := m.collection.Fields.GetByName(name)
	if field != nil && !sameValue(field, m.GetRaw(name), value) {
		m.changedIdentity.Set(name, true)
	}
}

// copyIdentityGuard gives the record its own copy of the changes of the source.
func (m *Record) copyIdentityGuard(source *Record) {
	if source.changedIdentity != nil {
		m.changedIdentity = store.New(source.changedIdentity.GetAll())
		m.loginKey = source.loginKey
	}
}

// omitUnchangedIdentity removes from data the guarded columns that the record
// didn't change.
func (m *Record) omitUnchangedIdentity(data map[string]any) {
	if m.changedIdentity == nil {
		return
	}
	for _, name := range loginIdentityFields {
		if !m.changedIdentity.Get(name) {
			delete(data, name)
		}
	}
}

// settleIdentity forgets the changes that the write of data has stored, once it
// is committed, so that a later save doesn't write them over newer values.
func (m *Record) settleIdentity(app App, data map[string]any) {
	if m.changedIdentity == nil {
		return
	}

	if key, ok := data[FieldNameTokenKey].(string); ok {
		m.loginKey.written(app, key)
	}

	written := map[string]any{}
	for _, name := range loginIdentityFields {
		if _, ok := data[name]; ok {
			written[name] = m.GetRaw(name)
		}
	}

	forget := func() {
		for name, value := range written {
			field := m.collection.Fields.GetByName(name)
			if field != nil && sameValue(field, m.GetRaw(name), value) {
				m.changedIdentity.Remove(name)
			}
		}
	}

	info := mainTxInfo(app)
	if info == nil {
		forget()
		return
	}
	info.onSettle(func(txErr error) {
		if txErr == nil {
			forget()
		}
	})
}

// refreshGuardedTokenKey generates a new token key if a guarded record changed
// its password or email and didn't set a new key itself.
func (m *Record) refreshGuardedTokenKey(stored *Record) {
	const hash = FieldNamePassword + ":hash"

	changed := (m.changedIdentity.Get(FieldNamePassword) && m.GetString(hash) != stored.GetString(hash)) ||
		(m.changedIdentity.Get(FieldNameEmail) && m.Email() != stored.Email())

	if changed && (!m.changedIdentity.Get(FieldNameTokenKey) || m.TokenKey() == stored.TokenKey()) {
		m.RefreshTokenKey()
		m.generatedKey = m.TokenKey()
	}
}

// replacedOwnWrite reports whether the instance has stored value and the row
// has another one now, eg. of a later save in the same transaction.
func (m *Record) replacedOwnWrite(app App, column string, value, current any) bool {
	base, written := m.baseOf(app, column)
	return written && identityValue(base.stored) == value && value != current
}

// resolveGuarded leaves out of data the email, password and token key that the
// guarded record or one of its copies has stored and that were replaced since.
// Another change of the email or password gets a fresh token key. stored are the
// locked values of the row.
func (m *Record) resolveGuarded(app App, data map[string]any, others *copyStores, stored *storedCredentials) {
	if m.changedIdentity == nil {
		return
	}
	replaced := func(column string) bool {
		value, ok := data[column]
		current, _ := stored.value(column)
		return ok && !m.chosenByModel(column, value) &&
			(m.replacedWrite(app, column, value, current, others) || m.replacedOwnWrite(app, column, value, current))
	}

	dropped, changed := false, false
	for _, column := range []string{FieldNameEmail, FieldNamePassword} {
		if replaced(column) {
			delete(data, column)
			dropped = true
		} else if value, ok := data[column]; ok {
			current, _ := stored.value(column)
			changed = changed || !areValuesEqual(value, current)
		}
	}
	// the state belongs to the address that was left out
	if _, ok := data[FieldNameEmail]; !ok && dropped && m.Email() != stored.email {
		delete(data, FieldNameVerified)
	}

	key, hasKey := data[FieldNameTokenKey]
	generated := hasKey && key == m.generatedKey && m.generatedKey != ""
	switch {
	case !hasKey || (!replaced(FieldNameTokenKey) && (!dropped || !generated)):
	case changed:
		m.RefreshTokenKey()
		m.generatedKey = m.TokenKey()
		data[FieldNameTokenKey] = m.TokenKey()
	default:
		delete(data, FieldNameTokenKey)
	}
}

// RecordPatchOp is a submitted relative modifier, eg. {"n+", 1}.
type RecordPatchOp struct {
	Key   string
	Value any
}

// RecordWriteCheck authorizes the values that an update is about to write when
// they are applied again. row is the locked stored record and target the
// record with the values to write.
type RecordWriteCheck func(txApp App, row *Record, target *Record) error

// recordArm marks a loaded record whose next successful write keeps the
// concurrent changes of others. The record and its clones share it, so that it
// applies to exactly one write.
type recordArm struct {
	require  []string
	check    RecordWriteCheck
	spent    atomic.Bool // claimed by a write, released if it fails or is rolled back
	disarmed atomic.Bool

	shared  atomic.Bool         // the record was copied with its modifiers
	mu      sync.Mutex          // guards applied
	applied map[opRow]opWriter  // the transaction that stored a modifier operation
	row     string              // see [Record.rowKey], of the loaded record
	bound   map[*patchOpID]bool // the operations of BindRecordPatch, not of hooks
}

// derivedWrite holds the values that a write in a transaction has set on a
// record. If the transaction is rolled back, the record and its copies remove
// them on their next access to the field data, so that a copy is changed only by
// the goroutine that uses it.
type derivedWrite struct {
	derived    map[string]any
	previous   map[string]any
	ids        map[string][]*patchOpID // of the modifiers that were applied
	earlier    *derivedWrite           // the one before in an open transaction
	rolledBack atomic.Bool
	mu         sync.Mutex // the concurrent readers of a record
}

// fieldModifier are the relative modifiers that produced the current value of a field.
type fieldModifier struct {
	ops  []RecordPatchOp
	ids  []*patchOpID // of the ops, the same in all copies of the record
	base any          // the stored value from which the current one was computed
	over *baseWrite   // the open write that stored base as a plain value
}

// ArmRecordWrite makes the next successful save of a freshly loaded record
// write only the changed columns, on top of the stored values. The later saves
// are regular ones.
//
// It does nothing for a record that wasn't loaded or was already saved.
func ArmRecordWrite(record *Record) {
	if record.arm == nil && !record.saved && !record.IsNew() && record.Original().Id != "" {
		record.arm = &recordArm{row: record.rowKey()}
		record.trackChanges()
	}
}

func (m *Record) isArmed() bool {
	return m.arm != nil && !m.arm.spent.Load() && !m.arm.disarmed.Load() && m.isArmRow()
}

// claimArm takes the armed write, so that only one of the copies of a record
// that are saved at the same time does it.
func (m *Record) claimArm() bool {
	return m.isArmed() && m.arm.spent.CompareAndSwap(false, true)
}

// isRoleScoped reports whether the writes of app use the plain statement, see
// updateRecordRow.
func isRoleScoped(app App) bool {
	holder, ok := app.(interface{ hasScopedRole() bool })
	return ok && holder.hasScopedRole()
}

// settlePlainClaim gives back the arm that a plain write claimed: right away if
// the write failed, else if its transaction is rolled back.
func (m *Record) settlePlainClaim(app App, writeErr error) {
	arm := m.arm
	if writeErr != nil {
		arm.spent.Store(false)
		return
	}
	info := mainTxInfo(app)
	if info == nil {
		return
	}
	info.onSettle(func(txErr error) {
		if txErr != nil {
			arm.spent.Store(false)
		}
	})
}

// DisarmRecordWrite makes the next saves of the record and of its clones
// regular ones, eg. after the step that the record was armed for.
func DisarmRecordWrite(record *Record) {
	if record.arm != nil {
		record.arm.disarmed.Store(true)
	}
}

// pendingDerived returns the write whose values the record can still have.
func (m *Record) pendingDerived() *derivedWrite {
	if m.derived == nil {
		return nil
	}

	return m.derived.Load()
}

// setDerived gives the record its own reference to the write (it can be nil).
func (m *Record) setDerived(write *derivedWrite) {
	if write == nil {
		m.derived = nil
		return
	}
	m.derived = &atomic.Pointer[derivedWrite]{}
	m.derived.Store(write)
}

// settle removes the values of a rolled back write. It must be called before
// every access to the field data.
func (m *Record) settle() {
	if m.derived != nil {
		m.settleRolledBack()
	}
}

func (m *Record) settleRolledBack() {
	write := m.derived.Load()
	if write == nil || !write.rolledBack.Load() {
		return
	}

	write.mu.Lock()
	defer write.mu.Unlock()

	if m.derived.Load() != write {
		return // by another reader
	}
	rest := write
	for ; rest != nil && rest.rolledBack.Load(); rest = rest.earlier {
		for name, derived := range rest.derived {
			m.restoreDerived(name, derived, rest.previous[name], rest.ids[name])
		}
	}
	m.derived.Store(rest)
}

// settleAgain settles the values set by an operation during which the write was
// rolled back, since they can be based on the values from before.
func (m *Record) settleAgain(write *derivedWrite) {
	if write != nil && write.rolledBack.Load() {
		m.derived.Store(write)
		m.settle()
	}
}

func (m *Record) restoreDerived(name string, derived, previous any, ids []*patchOpID) {
	field := m.collection.Fields.GetByName(name)
	current := m.rawValue(name) // GetRaw would settle again
	file, isFile := field.(*FileField)
	modifier, isModified := m.modifiers[name]

	defer m.keepChange(name) // the change isn't stored, its value can be another

	switch {
	case isModified && !isFile && !modifier.lostBase():
		// on top of the previous value, unless the modifiers were replaced
		if len(modifier.ids) >= len(ids) && slices.Equal(modifier.ids[:len(ids)], ids) {
			modifier.base, modifier.ops = previous, modifier.ops[len(ids):]
		}
		m.data.Set(name, m.applyOps(name, modifier))
	case sameValue(field, current, derived):
		m.data.Set(name, previous)
	case isFile:
		m.data.Set(name, file.undoDerived(current, derived, previous))
	}
}

// applyOps returns the value of a field with the modifiers applied again.
func (m *Record) applyOps(name string, modifier fieldModifier) any {
	tmp := m.Original()
	tmp.SetRaw(name, modifier.base)
	for _, op := range modifier.ops {
		tmp.SetIfFieldExists(op.Key, op.Value)
	}

	return tmp.GetRaw(name)
}

// undoDerived applies the changes made to the derived value on top of previous.
func (f *FileField) undoDerived(current, derived, previous any) any {
	cur, der := f.toSliceValue(current), f.toSliceValue(derived)
	removed := f.excludeFiles(der, cur)
	prev := f.toSliceValue(previous)
	added := f.excludeFiles(f.excludeFiles(cur, der), prev)
	kept := f.excludeFiles(prev, removed)

	return f.normalizeValue(append(kept, added...))
}

// names replaces the uploads of a value with their names, which is what the
// record has after a write, also a rolled back one.
func (f *FileField) names(value any) any {
	files := slices.Clone(f.toSliceValue(value))
	for i, v := range files {
		files[i] = f.getFileName(v)
	}

	return f.normalizeValue(files)
}

// KeepRecordValues remembers the values of the fields, and of the autodate
// fields, which a save sets also if it fails. The returned function puts them
// back. Use it only for a save that is known to have written nothing.
func KeepRecordValues(record *Record, names ...string) (putBack func()) {
	for _, field := range record.collection.Fields {
		if _, ok := field.(*AutodateField); ok {
			names = append(names, field.GetName(), autodateLastKnownPrefix+field.GetName())
		}
	}

	values := make([]any, len(names))
	for i, name := range names {
		values[i] = record.GetRaw(name)
	}
	putChanges := record.keepChanges()

	return func() {
		for i, name := range names {
			record.SetRaw(name, values[i])
		}
		putChanges()
	}
}

// RequireUnchanged makes the armed write of the record fail with
// [ErrRecordChanged] if the stored value of the column isn't the loaded one.
func RequireUnchanged(record *Record, column string) {
	if record.arm != nil {
		record.arm.require = append(record.arm.require, column)
	}
}

// IsRelativeModifier returns the field that key changes relatively to its stored value.
func IsRelativeModifier(collection *Collection, key string) (string, bool) {
	name := strings.Trim(key, "+-")
	if name == key || collection.Fields.GetByName(key) != nil {
		return "", false
	}
	f, ok := collection.Fields.GetByName(name).(SetterFinder)

	return name, ok && f.FindSetter(key) != nil
}

// BindRecordPatch arms the record and records the modifiers that produced its
// values, so that the armed write can apply them to the stored values. Setting
// a field to another value drops its modifiers.
//
// base is the loaded record from which the values were resolved (nil for the
// original state of record). check may be nil.
func BindRecordPatch(record *Record, base *Record, ops []RecordPatchOp, check RecordWriteCheck) {
	record.settle()
	ArmRecordWrite(record)
	if !record.isArmed() {
		return
	}
	if base == nil {
		base = record.Original()
	}
	record.arm.check = check

	modifiers := map[string]fieldModifier{}
	bound := map[*patchOpID]bool{}
	for _, op := range ops {
		name, ok := IsRelativeModifier(record.collection, op.Key)
		if !ok {
			continue
		}
		m, ok := modifiers[name]
		if !ok {
			m.base = base.GetRaw(name)
		}
		m.ops = append(m.ops, op)
		id := new(patchOpID)
		bound[id] = true
		m.ids = append(m.ids, id)
		modifiers[name] = m
	}
	record.modifiers = modifiers
	record.arm.bound = bound
}

// setModifier replaces the modifiers of a field (nil removes them).
//
// The map is copied on write because it is shared with the clones.
func (m *Record) setModifier(name string, modifier *fieldModifier) {
	modifiers := maps.Clone(m.modifiers)
	if modifiers == nil {
		modifiers = map[string]fieldModifier{}
	}
	if modifier == nil {
		delete(modifiers, name)
	} else {
		modifiers[name] = *modifier
	}
	m.modifiers = modifiers
}

// dropModifier ends the modifiers of a field that is set to another value.
func (m *Record) dropModifier(name string, value any) {
	if _, ok := m.modifiers[name]; !ok {
		return
	}
	if !sameValue(m.collection.Fields.GetByName(name), m.GetRaw(name), value) {
		m.setModifier(name, nil)
	}
}

// applySetter runs a field setter, keeping the modifiers that are applied on
// top of the existing ones, eg. by a hook.
func (m *Record) applySetter(name string, setter SetterFunc, key string, value any) {
	m.settle()
	pending := m.pendingDerived()
	old, ok := m.modifiers[name]
	_, relative := IsRelativeModifier(m.collection, key)

	// a modifier that a hook sets on a request record is applied to the stored
	// value, unless the record has set another value before
	if relative && !ok && m.isRequestRecord() && m.hasBaseValue(name) {
		old, ok = fieldModifier{base: m.GetRaw(name), over: m.openAbsoluteWrite(name)}, true
	}

	setter(m, value)

	if ok && relative {
		ops := append(slices.Clone(old.ops), RecordPatchOp{key, value})
		ids := append(slices.Clone(old.ids), new(patchOpID))
		m.setModifier(name, &fieldModifier{ops: ops, ids: ids, base: old.base, over: old.over})
		m.holdModifiers()
	}
	m.settleAgain(pending)
}

// sameValue compares two raw values of a field (files are compared by name).
func sameValue(field Field, a, b any) bool {
	if f, ok := field.(*FileField); ok {
		return slices.EqualFunc(f.toSliceValue(a), f.toSliceValue(b), func(x, y any) bool {
			return f.getFileName(x) == f.getFileName(y)
		})
	}

	return areValuesEqual(a, b)
}
