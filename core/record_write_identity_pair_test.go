package core_test

// ruxbase: the email and verified columns are one pair, and a credential that
// was replaced isn't stored again by a copy

import (
	"errors"
	"reflect"
	"sync"
	"testing"

	"github.com/AbdullahZaher/ruxbase/core"
)

var loadedKinds = map[string]func(r *core.Record){
	"plain":   func(*core.Record) {},
	"armed":   core.ArmRecordWrite,
	"guarded": core.GuardLoginIdentity,
	"both":    func(r *core.Record) { core.ArmRecordWrite(r); core.GuardLoginIdentity(r) },
}

// guarded reports whether prepare guards the record.
func guarded(prepare func(*core.Record)) bool {
	f := reflect.ValueOf(prepare).Pointer()
	return f == reflect.ValueOf(loadedKinds["guarded"]).Pointer() || f == reflect.ValueOf(loadedKinds["both"]).Pointer()
}

// saveModes run fn without a transaction, in one, in a released savepoint and
// with a scoped role.
var saveModes = map[string]func(app core.App, fn func(core.App) error) error{
	"none":        func(app core.App, fn func(core.App) error) error { return fn(app) },
	"transaction": func(app core.App, fn func(core.App) error) error { return app.RunInTransaction(fn) },
	"savepoint": func(app core.App, fn func(core.App) error) error {
		return app.RunInTransaction(func(tx core.App) error { return tx.RunInTransaction(fn) })
	},
	"scoped": func(app core.App, fn func(core.App) error) error {
		return core.RunInScopedTransaction(app, core.TransactionScope{Role: core.RLSAuthenticatedRole}, fn)
	},
}

func eachKindAndMode(t *testing.T, test func(t *testing.T, prepare func(*core.Record), mode string)) {
	for kind, prepare := range loadedKinds {
		for mode := range saveModes {
			t.Run(kind+"/"+mode, func(t *testing.T) { test(t, prepare, mode) })
		}
	}
}

func (f *identityFixture) saveIn(mode string, r *core.Record) {
	f.t.Helper()
	f.must(saveModes[mode](f.app, func(app core.App) error { return app.Save(r) }))
}

func TestRecordVerifiedNeverFollowsAnotherAddress(t *testing.T) {
	const unproven = "unproven@example.com"
	for name, otherAddress := range map[string]bool{"same row address": false, "replaced row address": true} {
		t.Run(name, func(t *testing.T) {
			eachKindAndMode(t, func(t *testing.T, prepare func(*core.Record), mode string) {
				f, id := newUnverifiedFixture(t)
				f.grantScoped()
				r := f.loadId(id)
				prepare(r)
				f.exec("UPDATE users SET verified = true WHERE id='" + id + "'") // the old address is confirmed
				if otherAddress {
					f.exec("UPDATE users SET email = 'confirmed@example.com' WHERE id='" + id + "'")
				}
				f.must(saveModes[mode](f.app, func(app core.App) error {
					r.Set("name", "x")
					if err := app.Save(r); err != nil {
						return err
					}
					r.SetEmail(unproven)
					r.SetVerified(false)
					return nil
				}))
				if r.Email() == unproven && r.Verified() {
					t.Error("the instance shows the new address as verified")
				}
				f.saveIn(mode, r)
				f.status(id, unproven, false)
			})
		})
	}
}

func TestRecordNewAddressIsWrittenWithItsVerifiedState(t *testing.T) {
	const unproven = "unproven@example.com"
	eachKindAndMode(t, func(t *testing.T, prepare func(*core.Record), mode string) {
		f, id := newUnverifiedFixture(t)
		f.grantScoped()
		r := f.loadId(id)
		prepare(r)
		f.exec("UPDATE users SET verified = true WHERE id='" + id + "'")
		r.SetEmail(unproven)
		r.SetVerified(false)
		f.saveIn(mode, r)
		f.status(id, unproven, false)
		if r.Verified() {
			t.Error("the instance shows the new address as verified")
		}
	})
}

func TestRecordChangeOfRolledBackCopyIsStored(t *testing.T) {
	const (
		mine   = "mine@example.com"
		others = "others@example.com"
	)
	eachKindAndMode(t, func(t *testing.T, prepare func(*core.Record), mode string) {
		for _, field := range []string{core.FieldNamePassword, core.FieldNameEmail, "name"} {
			f := newIdentityFixture(t, "users")
			f.grantScoped()
			r := f.load()
			id := r.Id
			prepare(r)
			set := func(r *core.Record, v string) {
				if field == core.FieldNamePassword {
					r.SetPassword(v)
				} else {
					r.Set(field, v)
				}
			}
			set(r, mine)
			c := r.Clone()
			abort := errors.New("abort")
			err := saveModes[mode](f.app, func(app core.App) error {
				if !app.IsTransactional() {
					return abort
				}
				f.must(app.Save(c))
				return abort
			})
			if !errors.Is(err, abort) {
				t.Fatal(err)
			}
			f.change(id, func(o *core.Record) { set(o, others) })
			// a guarded record is refused after a credential of others
			if err := f.app.Save(c); err != nil {
				if errors.Is(err, core.ErrRecordChanged) && field != "name" {
					continue
				}
				t.Fatal(err)
			}
			stored := f.loadId(id)
			ok := stored.GetString(field) == mine
			if field == core.FieldNamePassword {
				ok = stored.ValidatePassword(mine)
			}
			if !ok {
				t.Errorf("%s: reported as saved, but not stored", field)
			}
		}
	})
}

func TestRecordCopyDoesNotStoreReplacedCredentials(t *testing.T) {
	const ownKey = "keykeykeykeykeykeykeykeykeykeykeykeykey1"
	eachKindAndMode(t, func(t *testing.T, prepare func(*core.Record), mode string) {
		setup := func(t *testing.T) (*identityFixture, *core.Record) {
			f := newIdentityFixture(t, "users")
			f.grantScoped()
			r := f.load()
			prepare(r)
			return f, r
		}
		t.Run("password", func(t *testing.T) {
			f, r := setup(t)
			r.SetPassword(identityPassword2)
			c := r.Clone()
			f.saveIn(mode, r)
			r.SetPassword(identityPassword3)
			f.saveIn(mode, r)
			key := f.loadId(r.Id).TokenKey()
			c.Set("name", "of the copy")
			f.saveIn(mode, c)
			f.passwordRefused(r.Id, identityPassword2)
			stored := f.loadId(r.Id)
			if stored.TokenKey() != key || stored.GetString("name") != "of the copy" {
				t.Errorf("expected the key to stay and the name of the copy")
			}
			// a login never gets the key of others
			if c.TokenKey() == key && guarded(prepare) {
				t.Error("the copy got the key of others")
			}
		})
		t.Run("token key", func(t *testing.T) {
			f, r := setup(t)
			r.SetTokenKey(ownKey)
			c := r.Clone()
			f.saveIn(mode, r)
			old := f.tokens(r)
			r.SetPassword(identityPassword3)
			f.saveIn(mode, r)
			f.saveIn(mode, c)
			f.refused(old)
		})
		t.Run("email with another change left", func(t *testing.T) {
			f, r := setup(t)
			r.SetEmail("first@example.com")
			c := r.Clone()
			f.saveIn(mode, r)
			r.SetEmail("second@example.com")
			f.saveIn(mode, r)
			key := f.loadId(r.Id).TokenKey()
			c.SetPassword(identityPassword2)
			f.saveIn(mode, c)
			stored := f.loadId(r.Id)
			if stored.Email() != "second@example.com" || !stored.ValidatePassword(identityPassword2) {
				t.Errorf("expected the email to stay and the password of the copy, got %s", stored.Email())
			}
			if stored.TokenKey() == key {
				t.Error("expected a fresh token key")
			}
		})
	})
}

// a custom record that was copied while the write of its password was open
func TestRecordChangeAfterRolledBackCopyInTransaction(t *testing.T) {
	f := newIdentityFixture(t, "users")
	r := f.load()
	r.SetPassword(identityPassword2)
	err := f.app.RunInTransaction(func(tx core.App) error {
		f.must(tx.Save(r))
		_ = r.Clone()
		return errIdentityAbort
	})
	if !errors.Is(err, errIdentityAbort) {
		t.Fatal(err)
	}
	f.change(r.Id, func(o *core.Record) { o.SetPassword(identityPassword3) })
	f.must(f.app.Save(r))
	if !f.loadId(r.Id).ValidatePassword(identityPassword2) {
		t.Error("the change was reported as saved but isn't stored")
	}
}

// run with -race
func TestRecordCopiesShareNoPasswordValue(t *testing.T) {
	eachKindAndMode(t, func(t *testing.T, prepare func(*core.Record), mode string) {
		if mode != "none" {
			t.Skip("the copies are saved at the same time")
		}
		f := newIdentityFixture(t, "users")
		r := f.load()
		r.SetPassword(identityPassword2)
		f.must(f.app.Save(r))
		r = f.load()
		prepare(r)
		r.SetPassword(identityPassword3)
		copies := []*core.Record{r.Clone(), r.Fresh(), r}
		var wg sync.WaitGroup
		for _, c := range copies {
			wg.Add(1)
			go func() {
				defer wg.Done()
				c.Set("name", "x")
				if err := f.app.Save(c); err != nil && !errors.Is(err, core.ErrRecordChanged) {
					t.Error(err)
				}
			}()
		}
		wg.Wait()
	})
}
