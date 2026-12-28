package core

// ruxbase: a save of a record guarded by a login (see [GuardLoginIdentity]) that
// writes its identity requires that the stored tokenKey is still the one that the
// record knows, so that nothing is written and no usable token is issued after
// the account was changed or its sessions were revoked.

import (
	"slices"
	"sync"

	"ganigeorgiev.com/pocketbase/dbx"
)

// loginKey is the tokenKey that a guarded record and its copies know to be the
// stored one: the loaded one or the one of their own last write.
type loginKey struct {
	mu        sync.Mutex
	committed string
	pending   []*pendingLoginKey // written by transactions that aren't completed
}

type pendingLoginKey struct {
	tx    *dbx.Tx
	value string
}

func appTx(app App) *dbx.Tx {
	tx, _ := app.NonconcurrentDB().Unwrap().(*dbx.Tx)
	return tx
}

// mainTxInfo returns the state of the transaction of the main database in which
// app writes, or nil if its writes are committed at once. The app of an auxiliary
// transaction writes outside of one, unless it was opened in a main one, whose
// end then decides.
//
// A step that depends on the outcome of a record write has to be registered on
// it with onSettle.
func mainTxInfo(app App) *TxAppInfo {
	if appTx(app) == nil {
		return nil
	}
	return app.TxInfo().main
}

// expected returns the key that the row has when it is written by app.
func (k *loginKey) expected(app App) string {
	tx := appTx(app)

	k.mu.Lock()
	defer k.mu.Unlock()

	for _, p := range slices.Backward(k.pending) {
		if p.tx == tx {
			return p.value
		}
	}

	return k.committed
}

// written remembers the key that app has stored, until a rollback of its transaction.
func (k *loginKey) written(app App, value string) {
	info := mainTxInfo(app)
	if info == nil {
		k.mu.Lock()
		defer k.mu.Unlock()
		k.committed = value
		return
	}

	p := &pendingLoginKey{appTx(app), value}

	k.mu.Lock()
	k.pending = append(k.pending, p)
	k.mu.Unlock()

	info.onSettle(func(txErr error) {
		k.mu.Lock()
		defer k.mu.Unlock()
		k.pending = slices.DeleteFunc(k.pending, func(other *pendingLoginKey) bool { return other == p })
		if txErr == nil {
			k.committed = value
		}
	})
}

// writesIdentity reports whether data changes the identity of a guarded record.
func (m *Record) writesIdentity(data map[string]any) bool {
	if m.loginKey == nil {
		return false
	}
	for _, name := range []string{FieldNameEmail, FieldNamePassword, FieldNameTokenKey} {
		if _, ok := data[name]; ok {
			return true
		}
	}
	_, ok := data[FieldNameVerified]

	return ok && m.Verified() // only the known account gets verified
}

// requireLoginKey locks the row and fails with [ErrRecordChanged] if it isn't
// stored anymore with the known tokenKey.
func (m *Record) requireLoginKey(txApp App, table string, id any) error {
	var keys []string
	err := txApp.NonconcurrentDB().
		NewQuery("SELECT {{" + table + "}}.[[" + FieldNameTokenKey + "]] FROM {{" + table + "}} WHERE [[" + idColumn + "]] = {:id} FOR NO KEY UPDATE").
		Bind(dbx.Params{"id": id}).
		Column(&keys)
	if err != nil {
		return err
	}
	if len(keys) != 1 || keys[0] != m.loginKey.expected(txApp) {
		return ErrRecordChanged
	}

	return nil
}

// writeLoginChecked runs write, in a transaction that holds the row if data
// changes the identity of a guarded record or the credentials of another auth
// record (see record_identity_base.go).
func writeLoginChecked(
	app App,
	record *Record,
	model Model,
	data map[string]any,
	write func(App) error,
	affected *int64,
	written *recordWrite,
) error {
	if record != nil && record.changesCredentials(data) {
		return writeCredentialsChecked(app, record, model, data, write, func() *recordWrite {
			if *affected > 0 {
				// the order of the write, as in the base of the instance
				return &recordWrite{columns: data, seq: written.seq}
			}
			return &recordWrite{}
		})
	}
	if record == nil || !record.writesIdentity(data) {
		return write(app)
	}

	return app.RunInTransaction(func(txApp App) error {
		if err := record.requireLoginKey(txApp, model.TableName(), model.LastSavedPK()); err != nil {
			return err
		}
		return write(txApp)
	})
}
