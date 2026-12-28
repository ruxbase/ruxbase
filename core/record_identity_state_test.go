package core_test

// ruxbase: the verified status belongs to its address, the instance keeps a
// stored token key after a save and a save in a transaction writes it once

import (
	"errors"
	"strings"
	"testing"

	"github.com/AbdullahZaher/ruxbase/core"
)

func (f *identityFixture) exec(queries ...string) {
	f.t.Helper()
	for _, q := range queries {
		_, err := f.app.NonconcurrentDB().NewQuery(q).Execute()
		f.must(err)
	}
}

func newUnverifiedFixture(t *testing.T) (*identityFixture, string) {
	f := newIdentityFixture(t, "users")
	id := f.load().Id
	f.exec("UPDATE users SET verified = false")
	return f, id
}

// change saves a change of another instance of the record.
func (f *identityFixture) change(id string, change func(r *core.Record)) *core.Record {
	f.t.Helper()
	r := f.loadId(id)
	change(r)
	f.must(f.app.Save(r))
	return r
}

func (f *identityFixture) status(id, email string, verified bool) {
	f.t.Helper()
	s := f.loadId(id)
	if s.Email() != email || s.Verified() != verified {
		f.t.Errorf("expected %s verified=%v, got %s verified=%v", email, verified, s.Email(), s.Verified())
	}
}

const (
	ownEmail   = "own@example.com"
	otherEmail = "other@example.com"
)

func setOtherEmail(r *core.Record) { r.SetEmail(otherEmail) }

func TestRecordSaveVerifiedBelongsToAddress(t *testing.T) {
	arms := map[string]func(r *core.Record){
		"plain": func(r *core.Record) {},
		"armed": core.ArmRecordWrite,
		"ignore unchanged": func(r *core.Record) {
			r.IgnoreUnchangedFields(true)
		},
	}
	for armName, arm := range arms {
		t.Run(armName+"/verification of a replaced address", func(t *testing.T) {
			f, id := newUnverifiedFixture(t)
			r := f.loadId(id)
			f.change(id, setOtherEmail)
			arm(r)
			r.SetVerified(true)

			f.must(f.app.Save(r))

			f.status(id, otherEmail, false)
		})

		t.Run(armName+"/new address while the old one is verified", func(t *testing.T) {
			f, id := newUnverifiedFixture(t)
			r := f.loadId(id)
			f.change(id, func(o *core.Record) { o.SetVerified(true) })
			arm(r)
			r.SetEmail(ownEmail)
			r.SetVerified(false)

			f.must(f.app.Save(r))

			f.status(id, ownEmail, false)
		})

		t.Run(armName+"/copy after its address was replaced", func(t *testing.T) {
			f, id := newUnverifiedFixture(t)
			r := f.loadId(id)
			r.SetEmail(ownEmail)
			r.SetVerified(true)
			c := r.Clone()
			f.must(f.app.Save(r))
			f.change(id, func(o *core.Record) {
				o.SetEmail(otherEmail)
				o.SetVerified(false)
			})
			arm(c)
			c.SetEmailVisibility(!c.EmailVisibility())

			f.must(f.app.Save(c))

			f.status(id, otherEmail, false)
		})

		t.Run(armName+"/address that the row still has", func(t *testing.T) {
			f, id := newUnverifiedFixture(t)
			r := f.loadId(id)
			email := r.Email()
			f.change(id, func(o *core.Record) { o.SetPassword(identityPassword2) })
			arm(r)
			r.SetVerified(true)

			f.must(f.app.Save(r))

			f.status(id, email, true)
			if !f.loadId(id).ValidatePassword(identityPassword2) {
				t.Error("expected the later password to stay")
			}
		})
	}

	t.Run("removal for a replaced address", func(t *testing.T) {
		f, id := newUnverifiedFixture(t)
		f.change(id, func(o *core.Record) { o.SetVerified(true) })
		r := f.loadId(id)
		f.change(id, func(o *core.Record) {
			o.SetEmail(otherEmail)
			o.SetVerified(true)
		})
		r.SetVerified(false)

		f.must(f.app.Save(r))

		f.status(id, otherEmail, true)
	})

	t.Run("own removal", func(t *testing.T) {
		f, id := newUnverifiedFixture(t)
		r := f.change(id, func(o *core.Record) { o.SetVerified(true) })
		email := r.Email()
		r.SetVerified(false)

		f.must(f.app.Save(r))

		f.status(id, email, false)
	})

	t.Run("armed second save", func(t *testing.T) {
		f, id := newUnverifiedFixture(t)
		r := f.loadId(id)
		core.ArmRecordWrite(r)
		r.SetEmailVisibility(true)
		f.must(f.app.Save(r))
		f.change(id, setOtherEmail)
		r.SetVerified(true)

		f.must(f.app.Save(r))

		f.status(id, otherEmail, false)
	})

	t.Run("replaced during the save", func(t *testing.T) {
		f, id := newUnverifiedFixture(t)
		r := f.loadId(id)
		core.ArmRecordWrite(r)
		r.SetVerified(true)
		done := false
		f.app.OnRecordUpdateExecute("users").BindFunc(func(e *core.RecordEvent) error {
			if e.Record == r && !done {
				done = true
				f.change(id, setOtherEmail)
			}
			return e.Next()
		})

		f.must(f.app.Save(r))

		f.status(id, otherEmail, false)
	})

	t.Run("scoped role", func(t *testing.T) {
		f, id := newUnverifiedFixture(t)
		f.grantScoped()
		r := f.loadId(id)
		f.change(id, setOtherEmail)
		r.SetVerified(true)
		scope := core.TransactionScope{Role: core.RLSAuthenticatedRole}

		f.must(core.RunInScopedTransaction(f.app, scope, func(tx core.App) error { return tx.Save(r) }))

		f.status(id, otherEmail, false)
	})

	t.Run("superuser", func(t *testing.T) {
		f := newIdentityFixture(t, core.CollectionNameSuperusers)
		r := f.load()
		f.change(r.Id, setOtherEmail)
		r.SetEmail(ownEmail)

		f.must(f.app.Save(r))

		f.status(r.Id, ownEmail, true)
	})
}

// a completion callback that was registered before the save sees it as stored
func TestRecordSaveInEarlierCallback(t *testing.T) {
	for _, what := range []string{"password", "revocation"} {
		t.Run(what, func(t *testing.T) {
			f := newIdentityFixture(t, "users")
			r := f.load()
			var first map[string]string
			f.must(f.app.RunInTransaction(func(tx core.App) error {
				tx.TxInfo().OnComplete(func(error) error {
					first = f.tokens(r)
					if what == "password" {
						f.change(r.Id, func(o *core.Record) { o.SetPassword(identityPassword3) })
					} else {
						f.revoke()
					}
					r.SetEmailVisibility(!r.EmailVisibility())
					f.must(f.app.Save(r))
					return nil
				})
				r.SetPassword(identityPassword2)
				return tx.Save(r)
			}))

			f.refused(first)
			if what == "password" {
				f.passwordRefused(r.Id, identityPassword2)
			}
		})
	}
}

// a change whose commit has an unknown result counts as written
func TestRecordSaveAfterUnknownCommit(t *testing.T) {
	for _, inTx := range []bool{false, true} {
		name := "plain"
		if inTx {
			name = "transaction"
		}
		t.Run(name, func(t *testing.T) {
			f := newIdentityFixture(t, "users")
			r := f.load()
			r.SetPassword(identityPassword2)
			f.exec(
				`CREATE FUNCTION test_commit_fail() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN
				RAISE EXCEPTION 'test' USING ERRCODE = '40003'; END $$`,
				`CREATE CONSTRAINT TRIGGER test_commit_fail AFTER UPDATE ON users
				DEFERRABLE INITIALLY DEFERRED FOR EACH ROW EXECUTE FUNCTION test_commit_fail()`,
			)
			var err error
			if inTx {
				err = f.app.RunInTransaction(func(tx core.App) error { return tx.Save(r) })
			} else {
				err = f.app.Save(r)
			}
			if err == nil {
				t.Fatal("expected the commit to fail")
			}
			f.exec("DROP TRIGGER test_commit_fail ON users")
			f.change(r.Id, func(o *core.Record) { o.SetPassword(identityPassword3) })

			r.SetEmailVisibility(!r.EmailVisibility())
			f.must(f.app.Save(r))

			if !f.loadId(r.Id).ValidatePassword(identityPassword3) {
				t.Error("expected the later password to stay")
			}
		})
	}
}

// after a successful save the key of the instance is one that was stored
func TestRecordSaveLeavesStoredKeyInInstance(t *testing.T) {
	duplicate := func(f *identityFixture, r *core.Record) {
		r.SetEmail("test2@example.com")
		if err := f.app.Save(r); err == nil {
			f.t.Fatal("expected a duplicate")
		}
	}
	rolledBack := func(f *identityFixture, r *core.Record) {
		r.SetEmail(ownEmail)
		err := f.app.RunInTransaction(func(tx core.App) error {
			f.must(tx.Save(r))
			return errIdentityAbort
		})
		if !errors.Is(err, errIdentityAbort) {
			f.t.Fatal(err)
		}
	}
	cases := map[string]func(f *identityFixture, r *core.Record){
		"outdated email, own password": func(f *identityFixture, r *core.Record) {
			f.change(r.Id, setOtherEmail)
			r.SetPassword(identityPassword2)
			f.must(f.app.Save(r))
		},
		"outdated password, own email": func(f *identityFixture, r *core.Record) {
			f.change(r.Id, func(o *core.Record) { o.SetPassword(identityPassword2) })
			r.SetEmail(ownEmail)
			f.must(f.app.Save(r))
		},
		"refused change taken back": func(f *identityFixture, r *core.Record) {
			email := r.Email()
			duplicate(f, r)
			r.SetEmail(email)
		},
		"rolled back change taken back": func(f *identityFixture, r *core.Record) {
			email := r.Email()
			rolledBack(f, r)
			r.SetEmail(email)
		},
	}
	for name, run := range cases {
		t.Run(name, func(t *testing.T) {
			f := newIdentityFixture(t, "users")
			r := f.load()

			run(f, r)
			r.SetEmailVisibility(!r.EmailVisibility())
			f.must(f.app.Save(r))

			if r.TokenKey() != f.loadId(r.Id).TokenKey() {
				t.Error("expected the stored key in the instance")
			}
			f.accepted(f.tokens(r))
		})

		t.Run(name+", then revoked", func(t *testing.T) {
			f := newIdentityFixture(t, "users")
			r := f.load()
			run(f, r)
			f.must(f.app.RevokeUserSession(f.loadId(r.Id)))
			key := f.loadId(r.Id).TokenKey()

			r.SetEmailVisibility(!r.EmailVisibility())
			f.must(f.app.Save(r))

			if f.loadId(r.Id).TokenKey() != key {
				t.Error("expected the replacing key to stay")
			}
			if r.TokenKey() == key {
				t.Error("expected the instance not to get the replacing key")
			}
			f.refused(f.tokens(r))
		})
	}
}

func TestRecordSaveOwnTransactionThenLaterPassword(t *testing.T) {
	f := newIdentityFixture(t, "users")
	r := f.load()
	r.SetPassword(identityPassword2)
	f.must(f.app.RunInTransaction(func(tx core.App) error { return tx.Save(r) }))
	f.change(r.Id, func(o *core.Record) { o.SetPassword(identityPassword3) })

	r.SetEmailVisibility(!r.EmailVisibility())
	f.must(f.app.Save(r))

	f.passwordRefused(r.Id, identityPassword2)
}

// a credential save inside a transaction of the caller makes one attempt
func TestRecordSaveAttemptsInTransaction(t *testing.T) {
	for _, armed := range []bool{false, true} {
		for _, inTx := range []bool{false, true} {
			name := "plain"
			if armed {
				name = "armed"
			}
			if inTx {
				name += " in transaction"
			}
			t.Run(name, func(t *testing.T) {
				f := newIdentityFixture(t, "users")
				r := f.load()
				if armed {
					core.ArmRecordWrite(r)
				}
				r.SetPassword(identityPassword2)
				// the sequence counts the attempts, it isn't rolled back
				f.exec(
					"CREATE SEQUENCE test_attempts",
					`CREATE FUNCTION test_deadlock() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN
					IF nextval('test_attempts') = 1 THEN RAISE EXCEPTION 'test' USING ERRCODE = '40P01'; END IF;
					RETURN NEW; END $$`,
					"CREATE TRIGGER test_deadlock BEFORE UPDATE ON users FOR EACH ROW EXECUTE FUNCTION test_deadlock()",
				)
				attempts := func() (n int) {
					f.must(f.app.NonconcurrentDB().NewQuery("SELECT last_value FROM test_attempts").Row(&n))
					return n
				}

				if !inTx {
					f.must(f.app.Save(r))
					if n := attempts(); n != 2 {
						t.Errorf("expected a retry, got %d attempts", n)
					}
					return
				}

				err := f.app.RunInTransaction(func(tx core.App) error { return tx.Save(r) })
				if err == nil || !strings.Contains(err.Error(), "40P01") {
					t.Fatalf("expected the error of the statement, got %v", err)
				}
				if n := attempts(); n != 1 {
					t.Errorf("expected one attempt, got %d", n)
				}
			})
		}
	}
}

// a model with its own export decides the values that differ from its record
type exportingProxy struct {
	core.BaseRecordProxy
	column, value string
}

func (p *exportingProxy) DBExport(app core.App) (map[string]any, error) {
	data, err := p.ProxyRecord().DBExport(app)
	if err == nil {
		data[p.column] = p.value
	}
	return data, err
}

func TestRecordSaveModelExport(t *testing.T) {
	const exported = "exported_token_key_exported_token_key_0001"

	cases := map[string]struct {
		column, value string
		before        func(f *identityFixture, r *core.Record)
		stored        func(r *core.Record) string
		then          string // after the record is saved without the proxy
	}{
		"token key":               {"tokenKey", exported, func(*identityFixture, *core.Record) {}, (*core.Record).TokenKey, exported},
		"token key with password": {"tokenKey", exported, func(_ *identityFixture, r *core.Record) { r.SetPassword(identityPassword2) }, (*core.Record).TokenKey, exported},
		"email":                   {"email", ownEmail, func(*identityFixture, *core.Record) {}, (*core.Record).Email, ownEmail},
		// the loaded value, which the record doesn't have anymore; its own
		// address wasn't stored yet
		"loaded email": {"email", "test@example.com", func(_ *identityFixture, r *core.Record) { r.SetEmail(ownEmail) }, (*core.Record).Email, ownEmail},
	}
	for name, s := range cases {
		t.Run(name, func(t *testing.T) {
			f := newIdentityFixture(t, "users")
			r := f.load()
			if name == "loaded email" {
				f.change(r.Id, setOtherEmail)
			}
			s.before(f, r)
			proxy := &exportingProxy{column: s.column, value: s.value}
			proxy.SetProxyRecord(r)

			f.must(f.app.Save(proxy))

			if got := s.stored(f.loadId(r.Id)); got != s.value {
				t.Errorf("expected %q, got %q", s.value, got)
			}

			f.must(f.app.Save(r))

			if got := s.stored(f.loadId(r.Id)); got != s.then {
				t.Errorf("after the next save: expected %q, got %q", s.then, got)
			}
		})
	}
}

func TestRecordCopyAfterModelExport(t *testing.T) {
	const exported = "exported@example.com"

	f := newIdentityFixture(t, "users")
	r := f.load()
	r.SetEmail(ownEmail)
	clone := r.Clone()

	proxy := &exportingProxy{column: "email", value: exported}
	proxy.SetProxyRecord(r)
	f.must(f.app.Save(proxy))
	f.change(r.Id, setOtherEmail)

	// a value that only the model wrote is a new change of the copy
	clone.SetEmail(exported)
	f.must(f.app.Save(clone))

	if got := f.loadId(r.Id).Email(); got != exported {
		t.Errorf("expected %q, got %q", exported, got)
	}
}
