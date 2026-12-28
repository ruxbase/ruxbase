package core_test

// ruxbase: a save is pending only in a transaction of the main database. The
// app of an auxiliary transaction commits it at once, unless that transaction is
// inside a main one.

import (
	"errors"
	"testing"

	"github.com/AbdullahZaher/ruxbase/core"
)

// auxEnds runs save in an auxiliary transaction of app, which ends as told.
func auxEnds(f *identityFixture, app core.App, abort bool, save func(tx core.App)) {
	f.t.Helper()
	err := app.AuxRunInTransaction(func(tx core.App) error {
		save(tx)
		if abort {
			return errIdentityAbort
		}
		return nil
	})
	if abort != errors.Is(err, errIdentityAbort) || (!abort && err != nil) {
		f.t.Fatal(err)
	}
}

var auxOutcomes = map[string]bool{"committed": false, "rolled back": true}

// the records whose own state depends on the outcome of their saves
var auxRecords = map[string]func(r *core.Record){
	"plain":   func(*core.Record) {},
	"armed":   core.ArmRecordWrite,
	"guarded": core.GuardLoginIdentity,
}

func TestRecordSaveInAuxTransaction(t *testing.T) {
	for kind, prepare := range auxRecords {
		for outcome, abort := range auxOutcomes {
			t.Run(kind+"/"+outcome, func(t *testing.T) {
				f := newIdentityFixture(t, "users")
				r := f.load()
				prepare(r)
				r.SetPassword(identityPassword2)
				auxEnds(f, f.app, abort, func(tx core.App) { f.must(tx.Save(r)) })
				issued := f.tokens(r)
				f.accepted(issued)

				f.change(r.Id, func(o *core.Record) { o.SetPassword(identityPassword3) })
				r.SetEmailVisibility(!r.EmailVisibility())
				f.must(f.app.Save(r))

				f.refused(issued)
				f.passwordRefused(r.Id, identityPassword2)
			})
		}
	}
}

// the own next change of a guarded record needs the key that it has stored
func TestRecordSaveGuardedAfterAuxTransaction(t *testing.T) {
	for outcome, abort := range auxOutcomes {
		t.Run(outcome, func(t *testing.T) {
			f := newIdentityFixture(t, "users")
			r := f.load()
			core.GuardLoginIdentity(r)
			r.SetPassword(identityPassword2)
			auxEnds(f, f.app, abort, func(tx core.App) { f.must(tx.Save(r)) })

			r.SetPassword(identityPassword3)
			f.must(f.app.Save(r))

			f.passwordRefused(r.Id, identityPassword2)
		})
	}
}

// an auxiliary transaction inside a main one: the save ends with the main one
func TestRecordSaveInAuxTransactionOfMain(t *testing.T) {
	saves := map[string]func(f *identityFixture, aux core.App, r *core.Record){
		"save": func(f *identityFixture, aux core.App, r *core.Record) { f.must(aux.Save(r)) },
		"savepoint": func(f *identityFixture, aux core.App, r *core.Record) {
			f.must(aux.RunInTransaction(func(tx core.App) error { return tx.Save(r) }))
		},
	}
	for kind, prepare := range auxRecords {
		for name, save := range saves {
			t.Run(kind+"/"+name+"/main rolled back", func(t *testing.T) {
				f := newIdentityFixture(t, "users")
				r := f.load()
				prepare(r)
				r.SetPassword(identityPassword2)

				err := f.app.RunInTransaction(func(tx core.App) error {
					auxEnds(f, tx, false, func(aux core.App) { save(f, aux, r) })
					return errIdentityAbort
				})
				if !errors.Is(err, errIdentityAbort) {
					t.Fatal(err)
				}
				// the change of the instance wasn't stored yet
				f.must(f.app.Save(r))

				if !f.load().ValidatePassword(identityPassword2) {
					t.Error("expected the own password change to be stored")
				}
				f.accepted(f.tokens(r))
			})

			t.Run(kind+"/"+name+"/aux rolled back", func(t *testing.T) {
				f := newIdentityFixture(t, "users")
				r := f.load()
				prepare(r)
				r.SetPassword(identityPassword2)

				f.must(f.app.RunInTransaction(func(tx core.App) error {
					auxEnds(f, tx, true, func(aux core.App) { save(f, aux, r) })
					return nil
				}))
				issued := f.tokens(r)
				f.accepted(issued)

				f.change(r.Id, func(o *core.Record) { o.SetPassword(identityPassword3) })
				r.SetEmailVisibility(!r.EmailVisibility())
				f.must(f.app.Save(r))

				f.refused(issued)
				f.passwordRefused(r.Id, identityPassword2)
			})
		}
	}
}
