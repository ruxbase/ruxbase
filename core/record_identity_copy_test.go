package core_test

// ruxbase: a password or email change that a record and its copies share is not
// stored again after it was replaced

import (
	"errors"
	"sync"
	"testing"

	"github.com/AbdullahZaher/ruxbase/core"
)

var identityCopiers = map[string]func(r *core.Record) *core.Record{
	"clone": (*core.Record).Clone,
	"fresh": (*core.Record).Fresh,
}

// sharedChange is a change that a record and its copy hold, and the value that
// someone else stores afterwards.
type sharedChange struct {
	own, other func(r *core.Record)
	stored     func(r *core.Record) string
}

var sharedChanges = map[string]sharedChange{
	"password": {
		own:    func(r *core.Record) { r.SetPassword(identityPassword2) },
		other:  func(r *core.Record) { r.SetPassword(identityPassword3) },
		stored: func(r *core.Record) string { return r.GetString("password:hash") },
	},
	"email": {
		own:    func(r *core.Record) { r.SetEmail("own@example.com") },
		other:  func(r *core.Record) { r.SetEmail("other@example.com") },
		stored: func(r *core.Record) string { return r.Email() },
	},
}

// replace stores the value of someone else and returns it with the key and the
// session that follow.
func (f *identityFixture) replace(app core.App, id string, change sharedChange) (string, string, map[string]string) {
	f.t.Helper()
	other, err := app.FindRecordById(f.collection, id)
	f.must(err)
	change.other(other)
	f.must(app.Save(other))
	return change.stored(other), other.TokenKey(), f.tokens(other)
}

func (f *identityFixture) unchanged(id string, change sharedChange, value, key string, session map[string]string) {
	f.t.Helper()
	stored := f.loadId(id)
	if change.stored(stored) != value {
		f.t.Error("expected the later value to stay")
	}
	if stored.TokenKey() != key {
		f.t.Error("expected the later key to stay")
	}
	f.accepted(session)
}

func TestRecordCopySaveAfterLaterValue(t *testing.T) {
	arms := map[string]func(r *core.Record){
		"plain": func(r *core.Record) {},
		"armed": core.ArmRecordWrite,
	}
	for changeName, change := range sharedChanges {
		for copyName, copyOf := range identityCopiers {
			for armName, arm := range arms {
				t.Run(changeName+"/"+copyName+"/"+armName, func(t *testing.T) {
					f := newIdentityFixture(t, "users")
					r := f.load()
					change.own(r)
					c := copyOf(r)
					f.must(f.app.Save(r))
					value, key, session := f.replace(f.app, r.Id, change)
					arm(c)

					for range 2 {
						f.must(f.app.Save(c))
						f.unchanged(r.Id, change, value, key, session)
					}
					if changeName == "password" {
						f.passwordRefused(r.Id, identityPassword)
						f.passwordRefused(r.Id, identityPassword2)
					}
				})
			}
		}
	}
}

func TestRecordCopySaveTakenBeforeCommit(t *testing.T) {
	for changeName, change := range sharedChanges {
		t.Run(changeName, func(t *testing.T) {
			f := newIdentityFixture(t, "users")
			r := f.load()
			change.own(r)
			var c *core.Record
			f.must(f.app.RunInTransaction(func(tx core.App) error {
				f.must(tx.Save(r))
				c = r.Clone()
				return nil
			}))
			value, key, session := f.replace(f.app, r.Id, change)

			f.must(f.app.Save(c))
			f.unchanged(r.Id, change, value, key, session)
		})
	}
}

// the copy reads the row before the commit of the original and waits for its lock
func TestRecordCopySaveWaitingForTheRow(t *testing.T) {
	for changeName, change := range sharedChanges {
		t.Run(changeName, func(t *testing.T) {
			f := newIdentityFixture(t, "users")
			r := f.load()
			change.own(r)
			c := r.Clone()

			read := make(chan struct{})
			var once sync.Once
			f.app.OnRecordUpdateExecute("users").BindFunc(func(e *core.RecordEvent) error {
				if e.Record == c {
					once.Do(func() { close(read) })
				}
				return e.Next()
			})

			result := make(chan error, 1)
			var value, key string
			var session map[string]string
			f.must(f.app.RunInTransaction(func(tx core.App) error {
				f.must(tx.Save(r))
				value, key, session = f.replace(tx, r.Id, change)
				go func() { result <- f.app.Save(c) }()
				<-read
				return nil
			}))
			f.must(<-result)

			f.unchanged(r.Id, change, value, key, session)
		})
	}
}

func TestRecordCopySaveAfterRolledBackOriginal(t *testing.T) {
	rollbacks := map[string]func(f *identityFixture, r *core.Record){
		"transaction": func(f *identityFixture, r *core.Record) {
			err := f.app.RunInTransaction(func(tx core.App) error {
				f.must(tx.Save(r))
				return errIdentityAbort
			})
			if !errors.Is(err, errIdentityAbort) {
				f.t.Fatal(err)
			}
		},
		"savepoint": func(f *identityFixture, r *core.Record) {
			f.must(f.app.RunInTransaction(func(tx core.App) error {
				err := tx.RunInTransaction(func(nested core.App) error {
					f.must(nested.Save(r))
					return errIdentityAbort
				})
				if !errors.Is(err, errIdentityAbort) {
					f.t.Fatal(err)
				}
				return nil
			}))
		},
		"outer transaction": func(f *identityFixture, r *core.Record) {
			err := f.app.RunInTransaction(func(tx core.App) error {
				f.must(tx.RunInTransaction(func(nested core.App) error { return nested.Save(r) }))
				return errIdentityAbort
			})
			if !errors.Is(err, errIdentityAbort) {
				f.t.Fatal(err)
			}
		},
	}
	for changeName, change := range sharedChanges {
		for rollbackName, rollback := range rollbacks {
			for _, replaced := range []bool{false, true} {
				name := changeName + "/" + rollbackName
				if replaced {
					name += "/changed by someone else"
				}
				t.Run(name, func(t *testing.T) {
					f := newIdentityFixture(t, "users")
					r := f.load()
					change.own(r)
					c := r.Clone()
					rollback(f, r)
					if replaced {
						f.replace(f.app, r.Id, change)
					}

					f.must(f.app.Save(c))

					if change.stored(f.loadId(r.Id)) != change.stored(c) {
						t.Error("expected the change of the copy to be stored")
					}
					f.accepted(f.tokens(c))
				})
			}
		}
	}
}

func TestRecordSaveAfterRolledBackOuterTransaction(t *testing.T) {
	f := newIdentityFixture(t, "users")
	r := f.load()
	old := f.tokens(r)
	r.SetPassword(identityPassword2)
	err := f.app.RunInTransaction(func(tx core.App) error {
		f.must(tx.RunInTransaction(func(nested core.App) error { return nested.Save(r) }))
		return errIdentityAbort
	})
	if !errors.Is(err, errIdentityAbort) {
		t.Fatal(err)
	}
	f.accepted(old)

	f.must(f.app.Save(r))

	f.refused(old)
	f.passwordRefused(r.Id, identityPassword)
	f.accepted(f.tokens(r))
}

// a copy keeps its own later changes and revocations
func TestRecordCopyOwnChanges(t *testing.T) {
	change := sharedChanges["password"]
	saved := func(t *testing.T) (*identityFixture, *core.Record, map[string]string) {
		f := newIdentityFixture(t, "users")
		r := f.load()
		change.own(r)
		c := r.Clone()
		f.must(f.app.Save(r))
		_, _, session := f.replace(f.app, r.Id, change)
		return f, c, session
	}

	t.Run("own new password", func(t *testing.T) {
		f, c, session := saved(t)
		c.SetPassword("Third!2026-3xyz")

		f.must(f.app.Save(c))

		f.refused(session)
		if !f.loadId(c.Id).ValidatePassword("Third!2026-3xyz") {
			t.Error("expected the own password")
		}
		f.accepted(f.tokens(c))
	})

	t.Run("revocation", func(t *testing.T) {
		f, c, session := saved(t)

		f.must(f.app.RevokeUserSession(c))

		f.refused(session)
		if !f.loadId(c.Id).ValidatePassword(identityPassword3) {
			t.Error("expected the later password to stay")
		}
	})

	t.Run("outdated record with its own password", func(t *testing.T) {
		f := newIdentityFixture(t, "users")
		old := f.load()
		old.SetPassword("Third!2026-3xyz")
		_ = old.Clone()
		_, _, session := f.replace(f.app, old.Id, change)

		f.must(f.app.Save(old))

		f.refused(session)
		if !f.loadId(old.Id).ValidatePassword("Third!2026-3xyz") {
			t.Error("expected the own password")
		}
	})
}

func TestRecordCopiesAtTheSameTime(t *testing.T) {
	f := newIdentityFixture(t, "users")
	r := f.load()
	r.SetPassword(identityPassword2)

	copies := make([]*core.Record, 8)
	var wg sync.WaitGroup
	for i := range copies {
		wg.Add(1)
		go func() {
			defer wg.Done()
			copies[i] = r.Clone()
		}()
	}
	wg.Wait()
	f.must(f.app.Save(copies[0]))
	_, key, session := f.replace(f.app, r.Id, sharedChanges["password"])

	for _, c := range copies[1:] {
		f.must(f.app.Save(c))
	}

	f.unchanged(r.Id, sharedChanges["password"], f.loadId(r.Id).GetString("password:hash"), key, session)
	f.passwordRefused(r.Id, identityPassword2)
}
