package core

// ruxbase: an update of an auth record keeps the identity columns (see
// loginIdentityFields) that the instance didn't change.
//
// The base of an instance are the values that it knows to be stored: the loaded
// ones, replaced by the ones of its own committed writes. A write omits the
// columns that have their base value. If it still changes the email, password or
// token key, it locks the row and decides on the stored values, so that a token
// key that was replaced meanwhile isn't stored again.
//
// The records guarded by [GuardLoginIdentity] keep their own rules.

import (
	"database/sql"
	"errors"
	"maps"
	"slices"
	"sync/atomic"

	"ganigeorgiev.com/pocketbase/dbx"
)

// identityBase are the identity values stored by the writes of an instance.
// The loaded values aren't repeated in it.
type identityBase struct {
	committed map[string]any // replaced on change, never modified
	pending   []*pendingIdentity
}

// pendingIdentity are the values written by a transaction that isn't completed.
type pendingIdentity struct {
	tx         *dbx.Tx
	values     map[string]any
	rolledBack *atomic.Bool
}

// keepsIdentity reports whether the rules of this file apply to the record.
func (m *Record) keepsIdentity() bool {
	return m.changedIdentity == nil && m.collection.IsAuth()
}

// baseValue returns the value of the identity column that the row has, as far
// as the instance knows, when it is written by app.
func (m *Record) baseValue(app App, name string) any {
	if m.identityBase != nil {
		tx := appTx(app)
		for _, p := range slices.Backward(m.identityBase.pending) {
			if value, ok := p.values[name]; ok && p.tx == tx {
				return value
			}
		}
		if value, ok := m.identityBase.committed[name]; ok {
			return value
		}
	}

	return identityValue(m.originalData[name])
}

// identityValue returns the database form of the raw value of an identity column.
func identityValue(raw any) any {
	if v, ok := raw.(*PasswordFieldValue); ok && v != nil {
		return v.Hash
	}
	return raw
}

// copyIdentityBase gives the record the committed base of the source.
func (m *Record) copyIdentityBase(source *Record) {
	if source.identityBase != nil {
		m.identityBase = &identityBase{committed: source.identityBase.committed}
	}
}

func (m *Record) setCommittedBase(values map[string]any) {
	if m.identityBase == nil {
		m.identityBase = &identityBase{}
	}
	committed := maps.Clone(m.identityBase.committed)
	if committed == nil {
		committed = map[string]any{}
	}
	maps.Copy(committed, values)
	m.identityBase.committed = committed
}

// noteStoredIdentity remembers the identity values of data, which app has
// written to the row, once they are committed.
func (m *Record) noteStoredIdentity(app App, data map[string]any) {
	if !m.keepsIdentity() {
		return
	}

	values := m.ownValues(data)
	if len(values) == 0 {
		return
	}

	info := mainTxInfo(app)
	if info == nil {
		m.setCommittedBase(values)
		return
	}

	if m.identityBase == nil {
		m.identityBase = &identityBase{}
	}
	base := m.identityBase
	p := &pendingIdentity{appTx(app), values, new(atomic.Bool)}
	base.pending = append(base.pending, p)

	info.onSettle(func(txErr error) {
		base.pending = slices.DeleteFunc(base.pending, func(other *pendingIdentity) bool { return other == p })
		if txErr != nil && !isUnknownCommitError(txErr) {
			p.rolledBack.Store(true)
		}
		// the record may have been loaded again meanwhile
		if txErr == nil && m.identityBase == base {
			m.setCommittedBase(values)
		}
	})
}

// chosenByModel reports whether value, which a model exports for the column, isn't
// the one of its record (see [DBExporter]). Such a value is written as it is.
func (m *Record) chosenByModel(column string, value any) bool {
	return !areValuesEqual(value, identityValue(m.GetRaw(column)))
}

// ownValues returns the identity values of data that the record holds, without
// the ones that only its model chose.
func (m *Record) ownValues(data map[string]any) map[string]any {
	values := map[string]any{}
	for _, name := range loginIdentityFields {
		if value, ok := data[name]; ok && !m.chosenByModel(name, value) {
			values[name] = value
		}
	}

	return values
}

// omitStoredIdentity removes from data the identity columns that have their
// base value.
func (m *Record) omitStoredIdentity(app App, data map[string]any) {
	if !m.keepsIdentity() {
		return
	}
	for _, name := range loginIdentityFields {
		if value, ok := data[name]; ok && !m.chosenByModel(name, value) && areValuesEqual(value, m.baseValue(app, name)) {
			delete(data, name)
		}
	}
}

// changesCredentials reports whether data writes the email, password, token key
// or verified state of a record that the rules of this file apply to.
func (m *Record) changesCredentials(data map[string]any) bool {
	if !m.keepsIdentity() {
		return false
	}
	for _, name := range loginIdentityFields {
		if _, ok := data[name]; ok {
			return true
		}
	}

	return false
}

// storedCredentials are the locked values of the row.
type storedCredentials struct {
	email, password, tokenKey string
}

// lockCredentials locks the row and returns its values, or nil if there is none.
func lockCredentials(txApp App, table string, id any) (*storedCredentials, error) {
	db := txApp.NonconcurrentDB()

	stored := &storedCredentials{}
	err := runWithSessionRole(txApp, func() error {
		return db.Select(FieldNameEmail, FieldNamePassword, FieldNameTokenKey).
			From(table).
			AndWhere(dbx.HashExp{idColumn: id}).
			PostFragment("FOR NO KEY UPDATE").
			Build().
			Row(&stored.email, &stored.password, &stored.tokenKey)
	})
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}

	return stored, nil
}

// resolveCredentials decides on the locked values which identity columns of data
// are written:
//   - an email or password that was replaced since the record or one of its
//     copies stored it is removed;
//   - the verified state belongs to its address, see resolveVerified;
//   - the token key is renewed if the stored email or password changes, or if the
//     key that the caller set was replaced meanwhile, see resolveTokenKey.
func (m *Record) resolveCredentials(txApp App, data map[string]any, stored *storedCredentials) {
	_, hasEmail := data[FieldNameEmail]
	_, hasPassword := data[FieldNamePassword]
	_, hasKey := data[FieldNameTokenKey]

	changed := false
	for column, current := range map[string]string{FieldNameEmail: stored.email, FieldNamePassword: stored.password} {
		value, ok := data[column]
		switch {
		case !ok:
		case !m.chosenByModel(column, value) && m.replacedWrite(txApp, column, value, current):
			delete(data, column)
		case !areValuesEqual(value, current):
			changed = true
		}
	}

	m.resolveVerified(data, stored.email)

	if hasEmail || hasPassword || hasKey {
		m.resolveTokenKey(txApp, data, stored.tokenKey, changed)
	}
}

// replacedWrite reports whether value was written by the record or one of its
// copies, and was replaced since.
func (m *Record) replacedWrite(app App, column string, value, stored any) bool {
	return !areValuesEqual(value, stored) &&
		!areValuesEqual(m.baseValue(app, column), stored) &&
		m.sharedSet().wrote(column, value)
}

// resolveVerified decides the verified state together with the email: a new
// address is written with the state of the instance, another change of the
// state only if the row has the address of the instance.
func (m *Record) resolveVerified(data map[string]any, storedEmail string) {
	if value, ok := data[FieldNameVerified]; ok && m.chosenByModel(FieldNameVerified, value) {
		return
	}

	email, written := data[FieldNameEmail]
	switch {
	case written && !areValuesEqual(email, storedEmail):
		data[FieldNameVerified] = m.Verified()
	case !written && m.Email() != storedEmail:
		delete(data, FieldNameVerified)
	}
}

// resolveTokenKey sets in data the token key to write. A new key is also set in
// the record, so that the tokens that it issues are valid.
func (m *Record) resolveTokenKey(txApp App, data map[string]any, stored string, changed bool) {
	if value, ok := data[FieldNameTokenKey]; ok && m.chosenByModel(FieldNameTokenKey, value) {
		return
	}

	key := m.TokenKey()
	base := m.baseValue(txApp, FieldNameTokenKey)
	generated := key == m.generatedKey

	// a key that the record changed, and not one of a copy that was replaced
	own := !areValuesEqual(key, base) && !m.replacedWrite(txApp, FieldNameTokenKey, key, stored)
	if own && key != stored {
		if areValuesEqual(base, stored) && (changed || !generated) {
			data[FieldNameTokenKey] = key
			return
		}
		// a key set by the caller, replaced meanwhile
		changed = changed || !generated
	}

	if !changed {
		delete(data, FieldNameTokenKey)
		// a generated key that isn't stored gives way to the known one, which
		// issues no usable token if it was replaced
		if known, ok := base.(string); ok && generated && key != stored && key != known {
			m.SetTokenKey(known)
		}
		return
	}

	m.RefreshTokenKey()
	data[FieldNameTokenKey] = m.TokenKey()
	// a key generated only for another change doesn't have to be stored later
	if !own || generated {
		m.generatedKey = m.TokenKey()
	}
}

// refreshKeyOfChangedCredentials generates a new token key if the record changed
// its email or password, so that the hooks before the write see it. The write
// decides on the stored values, see resolveCredentials.
func (m *Record) refreshKeyOfChangedCredentials(app App) {
	if !areValuesEqual(m.TokenKey(), m.baseValue(app, FieldNameTokenKey)) {
		return
	}
	if areValuesEqual(m.Email(), m.baseValue(app, FieldNameEmail)) &&
		areValuesEqual(m.GetString(FieldNamePassword+":hash"), m.baseValue(app, FieldNamePassword)) {
		return
	}

	m.RefreshTokenKey()
	m.generatedKey = m.TokenKey()
}

// writeCredentialsChecked runs write, in a transaction that holds the row, after
// data was resolved against its stored values. written returns the values that
// write has stored.
func writeCredentialsChecked(
	app App,
	record *Record,
	model Model,
	data map[string]any,
	write func(App) error,
	written func() map[string]any,
) error {
	return app.RunInTransaction(func(txApp App) error {
		stored, err := lockCredentials(txApp, model.TableName(), model.LastSavedPK())
		if err != nil {
			return err
		}
		if stored != nil {
			record.resolveCredentials(txApp, data, stored)
		}
		if err := write(txApp); err != nil {
			return err
		}
		record.markSharedWrite(txApp, written())
		return nil
	})
}
