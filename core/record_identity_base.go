package core

// ruxbase: an update of an auth record keeps the identity columns (see
// loginIdentityFields) that the instance didn't change.
//
// A write omits the columns that have their base value (see record_base.go). If
// it still changes the email, password or token key, it locks the row and
// decides on the stored values, so that a token key that was replaced meanwhile
// isn't stored again.
//
// The records guarded by [GuardLoginIdentity] keep their own rules.

import (
	"database/sql"
	"errors"

	"ganigeorgiev.com/pocketbase/dbx"
)

// keepsIdentity reports whether the rules of this file apply to the record.
func (m *Record) keepsIdentity() bool {
	return m.changedIdentity == nil && m.collection.IsAuth()
}

// baseValue returns the value of the identity column that the row has, as far
// as the instance knows, when it is written by app.
func (m *Record) baseValue(app App, name string) any {
	base, _ := m.baseOf(app, name)
	return identityValue(base.stored)
}

// identityValue returns the database form of the raw value of an identity column.
func identityValue(raw any) any {
	if v, ok := raw.(*PasswordFieldValue); ok && v != nil {
		return v.Hash
	}
	return raw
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
func (m *Record) resolveCredentials(txApp App, data map[string]any, stored *storedCredentials, others *copyStores) {
	_, hasEmail := data[FieldNameEmail]
	_, hasPassword := data[FieldNamePassword]
	_, hasKey := data[FieldNameTokenKey]

	changed := false
	for column, current := range map[string]string{FieldNameEmail: stored.email, FieldNamePassword: stored.password} {
		value, ok := data[column]
		switch {
		case !ok:
		case !m.chosenByModel(column, value) && m.replacedWrite(txApp, column, value, current, others):
			delete(data, column)
		case !areValuesEqual(value, current):
			changed = true
		}
	}

	m.resolveVerified(data, stored.email)

	if hasEmail || hasPassword || hasKey {
		m.resolveTokenKey(txApp, data, stored.tokenKey, changed, others)
	}
}

// replacedWrite reports whether value was written by the record or one of its
// copies, was replaced since, and the instance doesn't know that: the row
// doesn't have the value that it knows, or a copy has written another one after
// it. The row can be back at the value that an older copy was loaded with.
func (m *Record) replacedWrite(app App, column string, value, stored any, others *copyStores) bool {
	if !others.replaced(column, value, stored) {
		return false
	}
	base, _ := m.baseOf(app, column)

	known := identityValue(base.stored)

	return known != stored || others.otherWrittenAfter(column, base.seq, known)
}

// value returns the locked value of the identity column.
func (s *storedCredentials) value(column string) (any, bool) {
	switch column {
	case FieldNameEmail:
		return s.email, true
	case FieldNamePassword:
		return s.password, true
	case FieldNameTokenKey:
		return s.tokenKey, true
	}

	return nil, false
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
func (m *Record) resolveTokenKey(txApp App, data map[string]any, stored string, changed bool, others *copyStores) {
	if value, ok := data[FieldNameTokenKey]; ok && m.chosenByModel(FieldNameTokenKey, value) {
		return
	}

	key := m.TokenKey()
	base := m.baseValue(txApp, FieldNameTokenKey)
	generated := key == m.generatedKey

	// a key that the record changed, and not one of a copy that was replaced
	own := !areValuesEqual(key, base) && !m.replacedWrite(txApp, FieldNameTokenKey, key, stored, others)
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
	written func() *recordWrite,
) error {
	return app.RunInTransaction(func(txApp App) error {
		stored, err := lockCredentials(txApp, model.TableName(), model.LastSavedPK())
		if err != nil {
			return err
		}
		if stored != nil {
			others, err := record.copyStores(txApp, stored.value)
			if err != nil {
				return err
			}
			record.resolveCredentials(txApp, data, stored, others)
		}
		if err := write(txApp); err != nil {
			return err
		}
		return record.markSharedWrite(txApp, model.TableName(), model.LastSavedPK(), written())
	})
}

// resolvePlainGuarded is resolveGuarded for the plain statement of a scoped
// role. txApp holds the row if data changes the identity.
func (m *Record) resolvePlainGuarded(txApp App, model Model, data map[string]any) error {
	if (m.sharedSet() == nil && m.base == nil) || !m.writesIdentity(data) {
		return nil
	}
	stored, err := lockCredentials(txApp, model.TableName(), model.LastSavedPK())
	if err != nil || stored == nil {
		return err
	}
	others, err := m.copyStores(txApp, stored.value)
	if err != nil {
		return err
	}
	m.resolveGuarded(txApp, data, others, stored)

	return nil
}

// readWriter reads the writer of the plain statement of a scoped role, which a
// copy that is taken before the commit needs.
func (m *Record) readWriter(app App, model Model, write *recordWrite) error {
	if mainTxInfo(app) == nil {
		return nil
	}
	var err error
	write.writer, _, err = writerOfRow(app, model.TableName(), model.LastSavedPK())

	return err
}
