package core_test

// ruxbase: a save of an auth record keeps the identity columns (email, password,
// tokenKey, verified) that it didn't change

import (
	"context"
	"database/sql"
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"ganigeorgiev.com/pocketbase/dbx"
	"github.com/AbdullahZaher/ruxbase/core"
	"github.com/AbdullahZaher/ruxbase/tests"
)

const (
	identityPassword  = "1234567890"
	identityPassword2 = "Changed!2026-1"
	identityPassword3 = "Another!2026-2"
)

var errIdentityAbort = errors.New("abort")

type identityFixture struct {
	t          *testing.T
	app        *tests.TestApp
	collection string
}

func newIdentityFixture(t *testing.T, collection string) *identityFixture {
	t.Helper()
	app, err := tests.NewTestApp()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(app.Cleanup)
	return &identityFixture{t: t, app: app, collection: collection}
}

func (f *identityFixture) must(err error) {
	f.t.Helper()
	if err != nil {
		f.t.Fatal(err)
	}
}

// load returns a freshly loaded instance of the test account.
func (f *identityFixture) load() *core.Record {
	f.t.Helper()
	r, err := f.app.FindAuthRecordByEmail(f.collection, "test@example.com")
	f.must(err)
	return r
}

func (f *identityFixture) loadId(id string) *core.Record {
	f.t.Helper()
	r, err := f.app.FindRecordById(f.collection, id)
	f.must(err)
	return r
}

func (f *identityFixture) revoke() {
	f.t.Helper()
	f.must(f.app.RevokeUserSession(f.load()))
}

// tokens returns one token of each type, signed with the key of the record.
func (f *identityFixture) tokens(r *core.Record) map[string]string {
	f.t.Helper()
	result := map[string]string{}
	for typ, generate := range map[string]func() (string, error){
		core.TokenTypeAuth:          r.NewAuthToken,
		core.TokenTypeFile:          r.NewFileToken,
		core.TokenTypePasswordReset: r.NewPasswordResetToken,
		core.TokenTypeVerification:  r.NewVerificationToken,
		core.TokenTypeEmailChange:   func() (string, error) { return r.NewEmailChangeToken("new@example.com") },
	} {
		token, err := generate()
		f.must(err)
		result[typ] = token
	}
	return result
}

func (f *identityFixture) refused(tokens map[string]string) {
	f.t.Helper()
	for typ, token := range tokens {
		if _, err := f.app.FindAuthRecordByToken(token, typ); err == nil {
			f.t.Errorf("expected the %s token to be refused", typ)
		}
	}
}

func (f *identityFixture) accepted(tokens map[string]string) {
	f.t.Helper()
	for typ, token := range tokens {
		if _, err := f.app.FindAuthRecordByToken(token, typ); err != nil {
			f.t.Errorf("expected the %s token to be accepted: %v", typ, err)
		}
	}
}

func (f *identityFixture) storedKey() string {
	f.t.Helper()
	return f.load().TokenKey()
}

func (f *identityFixture) passwordRefused(id, password string) {
	f.t.Helper()
	if f.loadId(id).ValidatePassword(password) {
		f.t.Errorf("expected the replaced password to be refused")
	}
}

var identityCollections = []string{"users", core.CollectionNameSuperusers}

func TestRecordSaveKeepsReplacedIdentity(t *testing.T) {
	cases := []struct {
		name            string
		passwordChanged bool // the replaced password must stay refused
		run             func(f *identityFixture, old *core.Record)
	}{
		{"clone of a password change", true, func(f *identityFixture, old *core.Record) {
			r := f.load()
			r.SetPassword(identityPassword2)
			c := r.Clone()
			f.must(f.app.Save(r))
			f.must(f.app.Save(c))
		}},
		{"fresh of a password change", true, func(f *identityFixture, old *core.Record) {
			r := f.load()
			r.SetPassword(identityPassword2)
			c := r.Fresh()
			f.must(f.app.Save(r))
			f.must(f.app.Save(c))
		}},
		{"outdated record, other field", true, func(f *identityFixture, old *core.Record) {
			r := f.load()
			r.SetPassword(identityPassword2)
			f.must(f.app.Save(r))
			old.Set("verified", old.Verified())
			old.SetEmailVisibility(!old.EmailVisibility())
			f.must(f.app.Save(old))
		}},
		{"outdated record, own password", true, func(f *identityFixture, old *core.Record) {
			r := f.load()
			r.SetPassword(identityPassword2)
			f.must(f.app.Save(r))
			old.SetPassword(identityPassword3)
			f.must(f.app.Save(old))
			if !f.load().ValidatePassword(identityPassword3) {
				f.t.Error("expected the own password change to be stored")
			}
			f.accepted(f.tokens(old)) // the instance has the stored key
		}},
		{"outdated record after a revocation", false, func(f *identityFixture, old *core.Record) {
			f.revoke()
			old.SetEmailVisibility(!old.EmailVisibility())
			f.must(f.app.Save(old))
		}},
		{"armed record saved twice around a revocation", false, func(f *identityFixture, old *core.Record) {
			core.ArmRecordWrite(old)
			old.SetEmailVisibility(!old.EmailVisibility())
			f.must(f.app.Save(old))
			f.revoke()
			old.SetEmailVisibility(!old.EmailVisibility())
			f.must(f.app.Save(old))
		}},
		{"armed password change saved twice around a revocation", true, func(f *identityFixture, old *core.Record) {
			core.ArmRecordWrite(old)
			old.SetPassword(identityPassword2)
			f.must(f.app.Save(old))
			issued := f.tokens(old)
			f.revoke()
			old.SetEmailVisibility(!old.EmailVisibility())
			f.must(f.app.Save(old))
			f.refused(issued)
		}},
		{"saved after a rolled back save", false, func(f *identityFixture, old *core.Record) {
			err := f.app.RunInTransaction(func(tx core.App) error {
				old.SetEmailVisibility(!old.EmailVisibility())
				f.must(tx.Save(old))
				return errIdentityAbort
			})
			if !errors.Is(err, errIdentityAbort) {
				f.t.Fatal(err)
			}
			f.revoke()
			f.must(f.app.Save(old))
		}},
		{"ignore unchanged fields", true, func(f *identityFixture, old *core.Record) {
			r := f.load()
			r.SetPassword(identityPassword2)
			f.must(f.app.Save(r))
			old.IgnoreUnchangedFields(true)
			old.SetEmailVisibility(!old.EmailVisibility())
			f.must(f.app.Save(old))
		}},
		{"ignore unchanged fields, own password", true, func(f *identityFixture, old *core.Record) {
			f.revoke()
			old.IgnoreUnchangedFields(true)
			old.SetPassword(identityPassword2)
			f.must(f.app.Save(old))
			f.accepted(f.tokens(old))
		}},
		{"custom model proxy", false, func(f *identityFixture, old *core.Record) {
			f.revoke()
			proxy := &identityProxy{}
			proxy.SetProxyRecord(old)
			old.SetEmailVisibility(!old.EmailVisibility())
			f.must(f.app.Save(proxy))
		}},
		{"copy of the original state", false, func(f *identityFixture, old *core.Record) {
			f.must(f.app.Save(old))
			f.revoke()
			f.must(f.app.Save(old.Original()))
		}},
	}

	for _, collection := range identityCollections {
		for _, s := range cases {
			t.Run(collection+"/"+s.name, func(t *testing.T) {
				f := newIdentityFixture(t, collection)
				old := f.load()
				tokens := f.tokens(old)

				s.run(f, old)

				f.refused(tokens)
				if s.passwordChanged {
					f.passwordRefused(old.Id, identityPassword)
				}
			})
		}
	}
}

type identityProxy struct {
	core.BaseRecordProxy
}

// a key that was replaced after the own save of the instance stays replaced
func TestRecordSaveAgainAfterReplacement(t *testing.T) {
	for _, inTx := range []bool{false, true} {
		for _, collection := range identityCollections {
			name := collection + "/plain"
			if inTx {
				name = collection + "/transaction"
			}
			t.Run(name, func(t *testing.T) {
				f := newIdentityFixture(t, collection)
				r := f.load()
				r.SetPassword(identityPassword2)
				if inTx {
					f.must(f.app.RunInTransaction(func(tx core.App) error { return tx.Save(r) }))
				} else {
					f.must(f.app.Save(r))
				}
				tokens := f.tokens(r)
				f.accepted(tokens)

				f.revoke()
				key := f.storedKey()
				r.SetEmailVisibility(!r.EmailVisibility())
				f.must(f.app.Save(r))

				f.refused(tokens)
				if f.storedKey() != key {
					t.Error("expected the replacing key to stay")
				}
			})
		}
	}
}

// a copy taken before, during or after a save doesn't bring back a key that was
// replaced by someone else
func TestRecordCopySaveAfterReplacement(t *testing.T) {
	copiers := map[string]func(r *core.Record) *core.Record{
		"clone": (*core.Record).Clone,
		"fresh": (*core.Record).Fresh,
	}
	for copyName, copyOf := range copiers {
		for _, when := range []string{"before the save", "before the commit", "after the commit"} {
			t.Run(copyName+" "+when, func(t *testing.T) {
				f := newIdentityFixture(t, "users")
				r := f.load()
				old := f.tokens(r)
				r.SetPassword(identityPassword2)

				var c *core.Record
				if when == "before the save" {
					c = copyOf(r)
				}
				f.must(f.app.RunInTransaction(func(tx core.App) error {
					if err := tx.Save(r); err != nil {
						return err
					}
					if when == "before the commit" {
						c = copyOf(r)
					}
					return nil
				}))
				if when == "after the commit" {
					c = copyOf(r)
				}
				first := f.tokens(r)

				f.revoke()
				f.must(f.app.Save(c))

				f.refused(old)
				f.refused(first)
				f.passwordRefused(r.Id, identityPassword)
			})
		}
	}
}

// the copy of a password change with the same password stored keeps the stored key
func TestRecordCopySaveKeepsSessionOfSamePassword(t *testing.T) {
	for _, when := range []string{"before the save", "before the commit", "after the commit"} {
		t.Run(when, func(t *testing.T) {
			f := newIdentityFixture(t, "users")
			r := f.load()
			r.SetPassword(identityPassword2)

			var c *core.Record
			if when == "before the save" {
				c = r.Clone()
			}
			f.must(f.app.RunInTransaction(func(tx core.App) error {
				if err := tx.Save(r); err != nil {
					return err
				}
				if when == "before the commit" {
					c = r.Clone()
				}
				return nil
			}))
			if when == "after the commit" {
				c = r.Clone()
			}
			session := f.tokens(r)
			key := f.storedKey()

			c.SetEmailVisibility(!c.EmailVisibility())
			f.must(f.app.Save(c))

			if f.storedKey() != key {
				t.Error("expected the stored key to stay")
			}
			f.accepted(session)
		})
	}
}

// the key is replaced between the read of the stored record that a save makes
// before its write and the write itself
func TestRecordSaveOverlappingReplacement(t *testing.T) {
	changes := map[string]func(f *identityFixture, r *core.Record){
		"other field":     func(f *identityFixture, r *core.Record) { r.SetEmailVisibility(!r.EmailVisibility()) },
		"own password":    func(f *identityFixture, r *core.Record) { r.SetPassword(identityPassword3) },
		"armed":           func(f *identityFixture, r *core.Record) { core.ArmRecordWrite(r); r.SetPassword(identityPassword3) },
		"own email":       func(f *identityFixture, r *core.Record) { r.SetEmail("other@example.com") },
		"unchanged value": func(f *identityFixture, r *core.Record) { r.SetTokenKey(r.TokenKey()) },
	}
	for name, change := range changes {
		t.Run(name, func(t *testing.T) {
			f := newIdentityFixture(t, "users")
			r := f.load()
			old := f.tokens(r)

			var key string
			var done bool
			f.app.OnRecordUpdateExecute("users").BindFunc(func(e *core.RecordEvent) error {
				if e.Record == r && !done {
					done = true
					f.revoke()
					key = f.storedKey()
				}
				return e.Next()
			})

			change(f, r)
			f.must(f.app.Save(r))

			f.refused(old)
			if name == "other field" || name == "unchanged value" {
				if got := f.loadId(r.Id).TokenKey(); got != key {
					t.Error("expected the replacing key to stay")
				}
			}
		})
	}
}

// a change that was rolled back is stored by the next save
func TestRecordSaveAfterRollback(t *testing.T) {
	changes := map[string]func(f *identityFixture, app core.App, r *core.Record){
		"token key": func(f *identityFixture, app core.App, r *core.Record) {
			r.RefreshTokenKey()
			f.must(app.Save(r))
		},
		"password": func(f *identityFixture, app core.App, r *core.Record) {
			r.SetPassword(identityPassword2)
			f.must(app.Save(r))
		},
		"revocation": func(f *identityFixture, app core.App, r *core.Record) {
			f.must(app.RevokeUserSession(r))
		},
	}
	rollbacks := map[string]func(f *identityFixture, run func(app core.App)){
		"transaction": func(f *identityFixture, run func(app core.App)) {
			err := f.app.RunInTransaction(func(tx core.App) error {
				run(tx)
				return errIdentityAbort
			})
			if !errors.Is(err, errIdentityAbort) {
				f.t.Fatal(err)
			}
		},
		"nested transaction": func(f *identityFixture, run func(app core.App)) {
			f.must(f.app.RunInTransaction(func(tx core.App) error {
				err := tx.RunInTransaction(func(nested core.App) error {
					run(nested)
					return errIdentityAbort
				})
				if !errors.Is(err, errIdentityAbort) {
					f.t.Fatal(err)
				}
				return nil
			}))
		},
	}

	for changeName, change := range changes {
		for rollbackName, rollback := range rollbacks {
			t.Run(changeName+"/"+rollbackName, func(t *testing.T) {
				f := newIdentityFixture(t, "users")
				r := f.load()
				old := f.tokens(r)

				rollback(f, func(app core.App) { change(f, app, r) })
				f.accepted(old)

				f.must(f.app.Save(r))

				f.refused(old)
				if changeName == "password" && !f.loadId(r.Id).ValidatePassword(identityPassword2) {
					t.Error("expected the password to be stored")
				}
				f.accepted(f.tokens(r))
			})
		}
	}
}

func TestRecordSaveAfterCreate(t *testing.T) {
	for _, inTx := range []bool{false, true} {
		name := "plain"
		if inTx {
			name = "transaction"
		}
		t.Run(name, func(t *testing.T) {
			f := newIdentityFixture(t, "users")
			collection, err := f.app.FindCollectionByNameOrId("users")
			f.must(err)
			r := core.NewRecord(collection)
			r.SetEmail("created@example.com")
			r.SetPassword(identityPassword)
			if inTx {
				f.must(f.app.RunInTransaction(func(tx core.App) error { return tx.Save(r) }))
			} else {
				f.must(f.app.Save(r))
			}
			old := f.tokens(r)

			f.must(f.app.RevokeUserSession(f.loadId(r.Id)))
			key := f.loadId(r.Id).TokenKey()

			r.SetEmailVisibility(true)
			f.must(f.app.Save(r))

			f.refused(old)
			if f.loadId(r.Id).TokenKey() != key {
				t.Error("expected the replacing key to stay")
			}
		})
	}
}

func TestRecordSaveExplicitTokenKey(t *testing.T) {
	const explicit = "explicit_token_key_explicit_token_key_0001"

	stored := func(f *identityFixture, r *core.Record, app core.App) {
		f.t.Helper()
		r.SetTokenKey(explicit)
		f.must(app.Save(r))
	}

	t.Run("loaded", func(t *testing.T) {
		f := newIdentityFixture(t, "users")
		stored(f, f.load(), f.app)
		if f.storedKey() != explicit {
			t.Error("expected the explicit key")
		}
	})

	t.Run("after the own save", func(t *testing.T) {
		f := newIdentityFixture(t, "users")
		r := f.load()
		r.SetPassword(identityPassword2)
		f.must(f.app.Save(r))
		stored(f, r, f.app)
		if f.storedKey() != explicit {
			t.Error("expected the explicit key")
		}
	})

	t.Run("after the own save in the same transaction", func(t *testing.T) {
		f := newIdentityFixture(t, "users")
		r := f.load()
		f.must(f.app.RunInTransaction(func(tx core.App) error {
			r.SetPassword(identityPassword2)
			f.must(tx.Save(r))
			stored(f, r, tx)
			return nil
		}))
		if f.storedKey() != explicit {
			t.Error("expected the explicit key")
		}
	})

	t.Run("replaced by someone else", func(t *testing.T) {
		f := newIdentityFixture(t, "users")
		r := f.load()
		f.revoke()
		key := f.storedKey()
		stored(f, r, f.app)
		got := f.storedKey()
		if got == explicit || got == key || got == "" {
			t.Errorf("expected a new random key, got %q", got)
		}
		f.accepted(f.tokens(r))
	})
}

func TestRecordSaveLegitimateChanges(t *testing.T) {
	for _, collection := range identityCollections {
		t.Run(collection, func(t *testing.T) {
			f := newIdentityFixture(t, collection)
			r := f.load()
			session := f.tokens(r)

			r.SetEmailVisibility(!r.EmailVisibility())
			f.must(f.app.Save(r))
			f.accepted(session)

			r.SetPassword(identityPassword2)
			f.must(f.app.Save(r))
			f.refused(session)
			changed := f.tokens(r)
			f.accepted(changed)

			r.SetEmailVisibility(!r.EmailVisibility())
			f.must(f.app.Save(r))
			f.accepted(changed)

			fresh := f.loadId(r.Id)
			if !fresh.ValidatePassword(identityPassword2) {
				t.Error("expected the new password")
			}
		})
	}
}

// the values of others that are shown in the instance after its armed save are
// not written back by its next save
func TestRecordSaveAfterShownValues(t *testing.T) {
	f := newIdentityFixture(t, "users")
	r := f.load()
	core.ArmRecordWrite(r)
	f.must(f.app.RunInTransaction(func(tx core.App) error {
		other, err := tx.FindRecordById("users", r.Id)
		f.must(err)
		other.SetEmail("other@example.com")
		f.must(tx.Save(other))
		r.SetEmailVisibility(!r.EmailVisibility())
		return tx.Save(r)
	}))
	if r.Email() != "other@example.com" {
		t.Fatalf("expected the stored email to be shown, got %q", r.Email())
	}
	other := f.loadId(r.Id)
	other.SetEmail("third@example.com")
	f.must(f.app.Save(other))

	r.SetEmailVisibility(!r.EmailVisibility())
	f.must(f.app.Save(r))

	if got := f.loadId(r.Id).Email(); got != "third@example.com" {
		t.Errorf("expected the stored email to stay, got %q", got)
	}
}

// grantScoped lets the authenticated role write the users, without policies.
func (f *identityFixture) grantScoped() {
	f.t.Helper()
	for _, q := range []string{
		"ALTER TABLE users DISABLE ROW LEVEL SECURITY",
		"GRANT SELECT ON ALL TABLES IN SCHEMA public TO " + core.RLSAuthenticatedRole,
		"GRANT UPDATE ON users TO " + core.RLSAuthenticatedRole,
		"GRANT DELETE ON _otps TO " + core.RLSAuthenticatedRole,
	} {
		_, err := f.app.NonconcurrentDB().NewQuery(q).Execute()
		f.must(err)
	}
}

func TestRecordSaveScopedRole(t *testing.T) {
	f := newIdentityFixture(t, "users")
	f.grantScoped()
	r := f.load()
	old := f.tokens(r)
	scope := core.TransactionScope{Role: core.RLSAuthenticatedRole}
	save := func() {
		f.must(core.RunInScopedTransaction(f.app, scope, func(tx core.App) error { return tx.Save(r) }))
	}

	f.revoke()
	key := f.storedKey()
	r.SetEmailVisibility(!r.EmailVisibility())
	save()
	f.refused(old)
	if f.storedKey() != key {
		t.Error("expected the replacing key to stay")
	}

	r.SetPassword(identityPassword2)
	save()
	f.refused(old)
	f.accepted(f.tokens(r))
	f.passwordRefused(r.Id, identityPassword)
}

// a save without identity changes takes no row lock and opens no transaction
func TestRecordSaveWithoutIdentityChangeAddsNoLock(t *testing.T) {
	f := newIdentityFixture(t, "users")
	r := f.load()

	db, ok := f.app.NonconcurrentDB().(*dbx.DB)
	if !ok {
		t.Fatalf("unexpected db %T", f.app.NonconcurrentDB())
	}
	var mu sync.Mutex
	var statements []string
	add := func(s string) {
		mu.Lock()
		defer mu.Unlock()
		statements = append(statements, s)
	}
	db.QueryLogFunc = func(_ context.Context, _ time.Duration, s string, _ *sql.Rows, _ error) { add(s) }
	db.ExecLogFunc = func(_ context.Context, _ time.Duration, s string, _ sql.Result, _ error) { add(s) }
	defer func() { db.QueryLogFunc, db.ExecLogFunc = nil, nil }()

	has := func(part string) bool {
		mu.Lock()
		defer mu.Unlock()
		return slices.ContainsFunc(statements, func(s string) bool { return strings.Contains(s, part) })
	}

	f.must(f.app.RunInTransaction(func(tx core.App) error {
		r.SetEmailVisibility(!r.EmailVisibility())
		return tx.Save(r)
	}))
	if !has("UPDATE") {
		t.Fatalf("expected the statements to be logged, got %v", statements)
	}
	if has("FOR NO KEY UPDATE") || has("SAVEPOINT") {
		t.Errorf("unexpected lock or savepoint: %v", statements)
	}

	// control: an identity change locks the row
	r.SetPassword(identityPassword2)
	f.must(f.app.Save(r))
	if !has("FOR NO KEY UPDATE") {
		t.Errorf("expected a lock, got %v", statements)
	}
}
